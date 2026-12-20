package dbfile

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Writer emits UTF-8 CSV (with a BOM for spreadsheet tools) or a JSON array.
// JSON cells are strings or null to keep decimal and BIGINT values lossless.
type Writer struct {
	out       *bufio.Writer
	csv       bool
	delimiter rune
	protect   bool
	names     []string
	rows      int64
	Protected int64
}

func NewWriter(dest io.Writer, names []string, options Options) (*Writer, error) {
	if len(names) == 0 || len(names) > maxColumns {
		return nil, errors.New("导出列数应为 1 到 4096")
	}
	for _, name := range names {
		if !utf8.ValidString(name) {
			return nil, errors.New("导出列名必须为有效的 UTF-8 文本")
		}
	}
	w := &Writer{out: bufio.NewWriterSize(dest, 64<<10), names: make([]string, len(names)), protect: options.Protect}
	switch options.Format {
	case "json":
		used := make(map[string]bool)
		for i, name := range names {
			if used[name] {
				return nil, fmt.Errorf("JSON 不允许重复列名 %.128q，请在 SQL 中设置别名或选择 CSV", name)
			}
			used[name] = true
			key, _ := json.Marshal(name)
			w.names[i] = string(key) + ":"
		}
		w.out.WriteString("[")
	case "csv":
		delim, err := options.delimiter()
		if err != nil {
			return nil, err
		}
		w.csv = true
		w.delimiter = delim
		w.out.WriteString("\xef\xbb\xbf")
		if options.Header {
			for i, name := range names {
				if i > 0 {
					w.out.WriteRune(delim)
				}
				w.field(name)
			}
			w.out.WriteString("\r\n")
		}
	default:
		return nil, errors.New("未知的导出文件格式")
	}
	return w, nil
}

func (w *Writer) field(value string) {
	if w.protect {
		trimmed := strings.TrimLeft(value, " \t\r\n")
		if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
			value = "'" + value
			w.Protected++
		}
	}
	// Always quote even a single empty column, which otherwise looks like a
	// blank record to CSV parsers. Quotes in a value are doubled.
	w.out.WriteByte('"')
	w.out.WriteString(strings.ReplaceAll(value, `"`, `""`))
	w.out.WriteByte('"')
}

func (w *Writer) Write(row []*string) error {
	if len(row) != len(w.names) {
		return errors.New("导出过程中列数变化，已停止写入")
	}
	for _, cell := range row {
		if cell != nil && !utf8.ValidString(*cell) {
			return errors.New("导出值必须为有效的 UTF-8 文本")
		}
	}
	if !w.csv {
		if w.rows > 0 {
			w.out.WriteByte(',')
		}
		w.out.WriteString("\n{")
	}
	for i, v := range row {
		if w.csv {
			if i > 0 {
				w.out.WriteRune(w.delimiter)
			}
			if v == nil {
				w.out.WriteString(`\N`)
				continue
			}
			value := *v
			if strings.HasPrefix(value, `\`) {
				value = `\` + value
			}
			w.field(value)
		} else {
			if i > 0 {
				w.out.WriteByte(',')
			}
			w.out.WriteString(w.names[i])
			data, err := json.Marshal(v)
			if err != nil {
				return err
			}
			w.out.Write(data)
		}
	}
	w.rows++
	if w.csv {
		_, err := w.out.WriteString("\r\n")
		return err
	}
	return w.out.WriteByte('}')
}
func (w *Writer) Finish() error {
	if !w.csv {
		w.out.WriteString("\n]\n")
	}
	return w.out.Flush()
}
