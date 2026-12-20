// Package dbfile reads and writes a table one record at a time. It never needs
// a database connection or the complete result set in memory.
package dbfile

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

const (
	maxRecord  = 3 << 20
	maxColumns = 4096
)

type Options struct {
	Format    string `json:"format"`
	Delimiter string `json:"delimiter"`
	Header    bool   `json:"header"`
	Protect   bool   `json:"protect"`
}

func (o Options) delimiter() (rune, error) {
	switch o.Delimiter {
	case "", ",":
		return ',', nil
	case "\t":
		return '\t', nil
	case ";":
		return ';', nil
	}
	return 0, errors.New("不支持的 CSV 分隔符")
}

type Reader struct {
	Columns   []string
	row       int
	first     []*string
	input     *io.LimitedReader
	csv       *csv.Reader
	json      *json.Decoder
	positions map[string]int
	ended     bool
}

func NewReader(source io.Reader, opt Options) (*Reader, error) {
	buffered := bufio.NewReaderSize(source, 64<<10)
	if prefix, _ := buffered.Peek(3); string(prefix) == "\xef\xbb\xbf" {
		_, _ = buffered.Discard(3)
	}
	r := &Reader{}
	switch opt.Format {
	case "csv":
		delim, err := opt.delimiter()
		if err != nil {
			return nil, err
		}
		// Apply the byte limit to the original input, before preserving CRLF.
		r.csv = csv.NewReader(transform.NewReader(buffered, &csvNewlines{separator: byte(delim)}))
		r.csv.Comma = delim
		values, err := r.csvRecord()
		if err != nil {
			if err == io.EOF {
				return nil, errors.New("CSV 文件为空")
			}
			return nil, fmt.Errorf("CSV 首行无效: %w", err)
		}
		r.Columns = make([]string, len(values))
		if opt.Header {
			copy(r.Columns, values)
		} else {
			for i := range r.Columns {
				r.Columns[i] = "列 " + strconv.Itoa(i+1)
			}
			r.first = parseCSV(values)
		}
	case "json":
		// encoding/json normally replaces invalid bytes with U+FFFD. Reject an
		// invalid stream before any token can be normalized and later imported.
		r.input = &io.LimitedReader{R: buffered, N: maxRecord}
		r.json = json.NewDecoder(transform.NewReader(r.input, encoding.UTF8Validator))
		r.json.UseNumber()
		if start, err := r.json.Token(); err != nil || start != json.Delim('[') {
			return nil, jsonReadError(err, "JSON 需要是由行对象组成的数组")
		}
		if !r.json.More() {
			_, err := r.json.Token()
			return nil, jsonReadError(err, "JSON 数组为空")
		}
		r.positions = make(map[string]int)
		var err error
		r.first, err = r.object(true)
		if err != nil {
			return nil, fmt.Errorf("JSON 第一行无效: %w", err)
		}
	default:
		return nil, errors.New("请选择 CSV 或 JSON")
	}
	if len(r.Columns) == 0 {
		return nil, errors.New("文件没有可导入的列")
	}
	for _, name := range r.Columns {
		if len(name) > 8192 {
			return nil, errors.New("文件列名超过长度限制")
		}
	}
	return r, nil
}

func jsonReadError(err error, reason string) error {
	if errors.Is(err, encoding.ErrInvalidUTF8) {
		return errors.New("请使用 UTF-8 编码的 JSON 文件")
	}
	if err != nil && err != io.EOF {
		return fmt.Errorf("%s: %w", reason, err)
	}
	return errors.New(reason)
}

// encoding/csv folds CRLF to LF even within quoted values. Duplicate just the
// CR inside those pairs so the parser removes the added byte. Record separators
// are untouched. Escaped double-quotes toggle state twice, including when the
// pair or a CRLF straddles two reads. The transform never buffers an entire row.
type csvNewlines struct {
	separator        byte
	quoted, cr       bool
	delimiters, size int
}

func (t *csvNewlines) Reset() { *t = csvNewlines{separator: t.separator} }

func (t *csvNewlines) Transform(dst, src []byte, _ bool) (written, consumed int, err error) {
	for _, b := range src {
		extra := t.quoted && t.cr && b == '\n'
		if written == len(dst) || extra && written+1 == len(dst) {
			return written, consumed, transform.ErrShortDst
		}
		t.size++
		if t.size > maxRecord {
			return written, consumed, errors.New("单条 CSV 记录超过 3 MiB")
		}
		switch {
		case b == '"':
			t.quoted = !t.quoted
		case !t.quoted && b == t.separator:
			// Reject a delimiter-heavy record before encoding/csv allocates
			// offsets and field positions for every column in the input.
			t.delimiters++
			if t.delimiters >= maxColumns {
				return written, consumed, errors.New("CSV 列数超过 4096")
			}
		case !t.quoted && b == '\n':
			t.delimiters, t.size = 0, 0
		}
		if extra {
			dst[written] = '\r'
			written++
		}
		dst[written] = b
		written++
		consumed++
		t.cr = b == '\r'
	}
	return written, consumed, nil
}

func (r *Reader) csvRecord() ([]string, error) {
	fields, err := r.csv.Read()
	if err != nil {
		return nil, err
	}
	if len(fields) > maxColumns {
		return nil, errors.New("CSV 列数超过 4096")
	}
	for _, value := range fields {
		if !utf8.ValidString(value) {
			return nil, errors.New("请使用 UTF-8 编码的 CSV 文件")
		}
	}
	return fields, nil
}

// CSV has no native null marker. Escape leading backslashes so the literal
// text "\N", the empty string and SQL NULL each have a distinct spelling.
func parseCSV(fields []string) []*string {
	values := make([]*string, len(fields))
	for i, value := range fields {
		if value == `\N` {
			continue
		}
		if strings.HasPrefix(value, `\\`) {
			value = value[1:]
		}
		// encoding/csv shares one backing string between all fields. A batch
		// mapping only a small column must not keep large skipped columns alive.
		if len(fields) > 1 {
			value = strings.Clone(value)
		}
		values[i] = &value
	}
	return values
}

func (r *Reader) object(first bool) ([]*string, error) {
	start, err := r.json.Token()
	if err != nil || start != json.Delim('{') {
		return nil, jsonReadError(err, "每一行都需要是 JSON 对象")
	}
	values := make([]*string, len(r.Columns))
	seen := make(map[string]bool, len(r.Columns))
	for r.json.More() {
		raw, err := r.json.Token()
		key, ok := raw.(string)
		if err != nil || !ok || seen[key] {
			return nil, jsonReadError(err, "JSON 列名重复或格式无效")
		}
		seen[key] = true
		index, exists := r.positions[key]
		if first {
			if len(r.Columns) >= maxColumns {
				return nil, errors.New("JSON 列数超过 4096")
			}
			index = len(r.Columns)
			r.positions[key] = index
			r.Columns = append(r.Columns, key)
			values = append(values, nil)
		} else if !exists {
			return nil, fmt.Errorf("出现第一行未定义的列 %.128q", key)
		}
		token, err := r.json.Token()
		if err != nil {
			// EOF after a colon is a truncated row. Only the closing array
			// delimiter plus an actual end of stream may finish the import.
			return nil, jsonReadError(err, "JSON 字段值不完整")
		}
		var cell string
		switch v := token.(type) {
		case nil:
			continue
		case json.Number:
			cell = v.String()
		case bool:
			cell = strconv.FormatBool(v)
		case string:
			cell = v
		default:
			return nil, fmt.Errorf("列 %.128q 包含嵌套对象或数组，请先转换为字符串", key)
		}
		values[index] = &cell
	}
	if end, err := r.json.Token(); err != nil || end != json.Delim('}') {
		return nil, jsonReadError(err, "JSON 行不完整")
	}
	if len(seen) != len(r.Columns) {
		return nil, errors.New("行字段不完整，请显式填写 null")
	}
	return values, nil
}

func (r *Reader) Read() ([]*string, error) {
	if r.ended {
		return nil, io.EOF
	}
	r.row++
	if r.first != nil {
		row := r.first
		r.first = nil
		return row, nil
	}
	var values []*string
	var err error
	if r.csv != nil {
		var fields []string
		fields, err = r.csvRecord()
		if err == nil {
			values = parseCSV(fields)
		}
	} else {
		r.input.N = maxRecord
		if r.json.More() {
			values, err = r.object(false)
		} else {
			r.ended = true
			if end, e := r.json.Token(); e != nil || end != json.Delim(']') {
				err = jsonReadError(e, "JSON 数组未正常结束")
			} else if _, e := r.json.Token(); e != io.EOF {
				err = jsonReadError(e, "JSON 数组后存在额外内容")
			} else {
				err = io.EOF
			}
		}
		if r.input.N == 0 {
			err = errors.New("单条 JSON 记录超过 3 MiB")
		}
	}
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("数据第 %d 行: %w", r.row, err)
	}
	return values, err
}
