package dbworker

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"build-studio/internal/dbdrivers"
	"build-studio/internal/queryclock"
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
	metadata := dbdrivers.MetadataTemplate(c.Engine)
	w.number(len(metadata.Kinds))
	for _, kind := range metadata.Kinds {
		w.str(kind)
	}
	namespace, quote := dbdrivers.Identifiers(c.Engine, "")
	w.str(namespace)
	w.str(quote)
	return w.finish()
}
func encodeCall(id uint32, r p.DBRequest) ([]byte, error) {
	if len(r.Batch) > p.DatabasePageLimit || len(r.ParamTypes) > maxColumns {
		return nil, errFrame
	}
	w := startFrame(id, 2)
	for _, s := range []string{r.Action, r.SQL, r.Catalog, r.Schema, r.Table, r.ObjectType, r.Cursor, r.Search, r.OwnerTable, r.SpecificName} {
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

func (r *decoder) objects() []p.DBObject {
	objects := make([]p.DBObject, r.count(2000))
	for i := range objects {
		o := &objects[i]
		o.Catalog, o.Schema, o.Name, o.Type, o.Comment = r.text(), r.text(), r.text(), r.text(), r.text()
		o.OwnerTable, o.SpecificName = r.text(), r.text()
	}
	return objects
}

func readReply(src io.Reader, id uint32, engine string, out *p.DBResponse) error {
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
	start := queryclock.Now()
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
	out.Streaming = r.flag()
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
	cells := nrows * len(out.Columns)
	if cells > maxCells || cells*4 > len(r.data) {
		return errFrame
	}
	out.Rows = make([][]*string, nrows)
	// Allocate the cell pointers, string headers and text once per page. The
	// builder only appends, so earlier cell strings remain valid throughout.
	values := make([]string, cells)
	pointers := make([]*string, cells)
	var text strings.Builder
	if cells > 0 {
		text.Grow(len(r.data) - cells*4)
	}
	for i := range out.Rows {
		base := i * len(out.Columns)
		end := base + len(out.Columns)
		row := pointers[base:end:end]
		for j := range row {
			length := r.number()
			if length == -1 {
				continue
			}
			offset := text.Len()
			text.Write(r.take(length))
			values[base+j] = text.String()[offset:]
			row[j] = &values[base+j]
		}
		out.Rows[i] = row
	}
	out.Objects = r.objects()
	out.Dependencies = r.objects()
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
	if r.flag() {
		current, schemas := r.text(), r.flag()
		template := dbdrivers.MetadataTemplate(engine)
		out.Metadata = &template
		for i, level := range template.Namespaces {
			if level.Field == "context" {
				template.Namespaces[i].Name = current
			}
		}
		template.Namespaces = slices.DeleteFunc(template.Namespaces, func(level p.DBNamespace) bool {
			return level.Field == "schema" && !schemas || level.Field == "context" && current == ""
		})
		candidates := out.Metadata.Kinds
		out.Metadata.Kinds = make([]string, r.count(len(candidates)))
		for i := range out.Metadata.Kinds {
			kind := r.text()
			if !slices.Contains(candidates, kind) || slices.Contains(out.Metadata.Kinds[:i], kind) {
				return errFrame
			}
			out.Metadata.Kinds[i] = kind
		}
		for range r.count(len(out.Metadata.Kinds)) {
			kind := r.text()
			if !slices.Contains(out.Metadata.Kinds, kind) || slices.Contains(out.Metadata.Definitions, kind) {
				return errFrame
			}
			out.Metadata.Definitions = append(out.Metadata.Definitions, kind)
		}
		for kind := range out.Metadata.Globals {
			if !slices.Contains(out.Metadata.Kinds, kind) {
				delete(out.Metadata.Globals, kind)
			}
		}
	} else if id == 0 {
		return errFrame
	}
	var timing *p.JDBCTiming
	if id != 0 {
		timing = &p.JDBCTiming{
			JavaUS: int64(r.number()), ExecuteUS: int64(r.number()), RowsUS: int64(r.number()),
			EncodeUS: int64(r.number()), Bytes: int(n) + 4,
		}
		if timing.JavaUS < 0 || timing.ExecuteUS < 0 || timing.RowsUS < 0 || timing.EncodeUS < 0 ||
			timing.ExecuteUS+timing.RowsUS+timing.EncodeUS > timing.JavaUS {
			return errFrame
		}
		timing.DecodeUS = queryclock.Since(start).Microseconds()
		out.Timing = &p.DBTiming{JDBC: timing}
	}
	if r.err != nil || len(r.data) != 0 {
		return errFrame
	}
	// Allow room for the Agent envelope, including the session id.
	start = queryclock.Now()
	if !fitsResponse(out, int(n)) {
		*out = p.DBResponse{Error: "结果过大，请缩小查询字段范围", InTransaction: out.InTransaction}
	}
	if timing != nil {
		timing.CheckUS = queryclock.Since(start).Microseconds()
	}
	return nil
}

// A frame byte expands to at most six bytes in escaped JSON. Row delimiters
// fit in the four-byte lengths for nonempty rows. Reserve another 512 bytes
// per column for keys and numeric fields, and 8 KiB for the envelope fields.
// Fall back to exact sizing for large pages and richer metadata responses.
func fitsResponse(out *p.DBResponse, frameBytes int) bool {
	const limit = p.DatabasePayloadLimit - 4096
	if len(out.Columns) > 0 && out.Metadata == nil && len(out.Objects)+len(out.Dependencies)+len(out.Indexes)+len(out.ForeignKeys) == 0 &&
		6*frameBytes+512*len(out.Columns)+8192 <= limit {
		return true
	}
	data, err := json.Marshal(out)
	return err == nil && len(data) <= limit
}
