package dbworker

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	p "build-studio/pkg/agentprotocol"
)

// Private protocol with Wire.java. All lengths and scalar values are big
// endian, strings are UTF-8 (-1 is SQL NULL). A frame starts with its byte
// count, excluding the count itself. Limit allocations on both sides.
const (
	maxFrame   = 4 << 20
	maxCells   = 100000
	maxColumns = 4096
)

var errFrame = errors.New("JDBC 消息格式错误或超过容量限制")

type encoder struct {
	data []byte
	err  error
}

func startFrame(id uint32, kind byte) *encoder {
	buf := make([]byte, 9, 256)
	binary.BigEndian.PutUint32(buf[4:], id)
	buf[8] = kind
	return &encoder{data: buf}
}
func (b *encoder) number(n int) {
	b.data = binary.BigEndian.AppendUint32(b.data, uint32(n))
}
func (b *encoder) str(s string) {
	if b.err != nil || len(s) > maxFrame-len(b.data) || !utf8.ValidString(s) {
		b.err = errFrame
		return
	}
	b.number(len(s))
	b.data = append(b.data, s...)
}
func (b *encoder) row(values []*string) {
	if len(values) > maxColumns {
		b.err = errFrame
		return
	}
	b.number(len(values))
	for _, v := range values {
		if v == nil {
			b.number(-1)
		} else {
			b.str(*v)
		}
	}
}
func (b *encoder) finish() ([]byte, error) {
	if b.err != nil || len(b.data) > maxFrame {
		return nil, errFrame
	}
	binary.BigEndian.PutUint32(b.data, uint32(len(b.data)-4))
	return b.data, nil
}

func encodeOpen(c Config) ([]byte, error) {
	if len(c.Properties) > 128 {
		return nil, errFrame
	}
	w := startFrame(0, 1)
	for _, s := range []string{c.Engine, c.Class, c.URL, c.Database, c.User, c.Password, c.TrustedCertificate} {
		w.str(s)
	}
	if c.ReadOnly {
		w.number(1)
	} else {
		w.number(0)
	}
	w.number(len(c.Properties))
	for k, v := range c.Properties {
		w.str(k)
		w.str(v)
	}
	return w.finish()
}
func encodeCall(id uint32, r p.DBRequest) ([]byte, error) {
	if len(r.Batch) > p.DatabasePageLimit || len(r.ParamTypes) > maxColumns {
		return nil, errFrame
	}
	w := startFrame(id, 2)
	for _, s := range []string{r.Action, r.SQL, r.Catalog, r.Schema, r.Table, r.ObjectType, r.Cursor, r.Search} {
		w.str(s)
	}
	w.number(r.Limit)
	w.number(r.Offset)
	w.number(r.Timeout)
	w.number(len(r.ParamTypes))
	for _, t := range r.ParamTypes {
		w.str(t)
	}
	w.row(r.Params)
	w.number(len(r.Batch))
	count := len(r.Params)
	for _, row := range r.Batch {
		count += len(row)
		if count > maxCells {
			return nil, errFrame
		}
		w.row(row)
	}
	return w.finish()
}
func encodeCancel(id uint32) []byte {
	b, _ := startFrame(id, 3).finish()
	return b
}

type decoder struct {
	data []byte
	err  error
}

func (r *decoder) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.data) {
		r.err = errFrame
		return nil
	}
	b := r.data[:n]
	r.data = r.data[n:]
	return b
}
func (r *decoder) number() int {
	b := r.take(4)
	if b == nil {
		return 0
	}
	return int(int32(binary.BigEndian.Uint32(b)))
}
func (r *decoder) count(maximum int) int {
	n := r.number()
	if n < 0 || n > maximum {
		r.err = errFrame
		return 0
	}
	return n
}
func (r *decoder) flag() bool {
	b := r.take(1)
	if b == nil || b[0] > 1 {
		r.err = errFrame
		return false
	}
	return b[0] == 1
}
func (r *decoder) text() string { return string(r.take(r.number())) }

func readReply(src io.Reader, id uint32, out *p.DBResponse) error {
	var size [4]byte
	if _, err := io.ReadFull(src, size[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n < 4 || n > maxFrame {
		return errFrame
	}
	r := decoder{data: make([]byte, n)}
	if _, err := io.ReadFull(src, r.data); err != nil {
		return err
	}
	if uint32(r.number()) != id {
		return errFrame
	}
	out.Error = r.text()
	out.SQLState = r.text()
	out.ErrorCode = r.number()
	out.InTransaction = r.flag()
	out.Lost = r.flag()
	out.ServerID = r.text()
	out.Message = r.text()
	out.Product = r.text()
	out.Version = r.text()
	out.Catalog = r.text()
	out.Schema = r.text()
	out.Compatibility = r.text()
	out.Cursor = r.text()
	out.More = r.flag()
	out.Truncated = r.flag()
	out.DDL = r.text()
	out.NativeDDL = r.flag()
	if b := r.take(8); b != nil {
		out.Affected = int64(binary.BigEndian.Uint64(b))
	}
	out.Columns = make([]p.DBColumn, r.count(maxColumns))
	for i := range out.Columns {
		c := &out.Columns[i]
		c.Name, c.Type, c.Default, c.Comment = r.text(), r.text(), r.text(), r.text()
		c.Nullable, c.PrimaryKey, c.AutoIncrement = r.flag(), r.flag(), r.flag()
		c.Generated = r.flag()
		c.Size, c.JDBCType = r.number(), r.number()
		if r.flag() {
			c.Scale = new(r.number())
		}
	}
	nrows := r.count(p.DatabasePageLimit)
	if nrows*len(out.Columns) > maxCells {
		return errFrame
	}
	out.Rows = make([][]*string, nrows)
	for i := range out.Rows {
		row := make([]*string, len(out.Columns))
		for j := range row {
			length := r.number()
			if length == -1 {
				continue
			}
			text := string(r.take(length))
			row[j] = &text
		}
		out.Rows[i] = row
	}
	out.Objects = make([]p.DBObject, r.count(2000))
	for i := range out.Objects {
		o := &out.Objects[i]
		o.Catalog, o.Schema, o.Name, o.Type, o.Comment = r.text(), r.text(), r.text(), r.text(), r.text()
	}
	out.Indexes = make([]p.DBIndex, r.count(maxColumns))
	left := maxCells
	for i := range out.Indexes {
		idx := &out.Indexes[i]
		idx.Name, idx.Unique = r.text(), r.flag()
		idx.Columns = make([]string, r.count(min(left, maxColumns)))
		left -= len(idx.Columns)
		for j := range idx.Columns {
			idx.Columns[j] = r.text()
		}
	}
	out.ForeignKeys = make([]p.DBForeignKey, r.count(maxColumns))
	left = maxCells
	for i := range out.ForeignKeys {
		key := &out.ForeignKeys[i]
		key.Name, key.Catalog, key.Schema, key.Table = r.text(), r.text(), r.text(), r.text()
		key.OnUpdate, key.OnDelete = r.text(), r.text()
		count := r.count(min(left, maxColumns))
		if count == 0 {
			return errFrame
		}
		left -= count
		key.Columns = make([]string, count)
		key.ReferencedColumns = make([]string, count)
		for j := range key.Columns {
			key.Columns[j], key.ReferencedColumns[j] = r.text(), r.text()
		}
	}
	if r.err != nil || len(r.data) != 0 {
		return errFrame
	}
	// Allow room for the Agent envelope, including the session id.
	if data, err := json.Marshal(out); err != nil || len(data) > p.DatabasePayloadLimit-4096 {
		*out = p.DBResponse{Error: "结果过大，请缩小查询字段范围", InTransaction: out.InTransaction}
	}
	return nil
}
