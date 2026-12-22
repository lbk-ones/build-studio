package studio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	p "build-studio/pkg/agentprotocol"
)

type mockValue func(row int64) string

type mockSource struct {
	row, total int64
	values     []mockValue // nil produces SQL NULL, distinct from an empty string
}

// A source owns just its rules and random streams. Rebuilding it with the same
// seed reproduces the preview even when the batch size changes.
func newMockSource(engine string, req DatabaseMock, columns []p.DBColumn) (*mockSource, error) {
	available := make(map[string]p.DBColumn, len(columns))
	for _, col := range columns {
		if _, writable := databaseImportType(engine, col); writable && !col.AutoIncrement {
			available[col.Name] = col
		}
	}
	src := &mockSource{total: int64(req.Rows)}
	for i, rule := range req.Columns {
		col, ok := available[rule.Name]
		if !ok {
			return nil, fmt.Errorf("字段 %.128q 不存在、重复或由数据库生成", rule.Name)
		}
		delete(available, rule.Name)
		rng := rand.New(rand.NewPCG(uint64(req.Seed), uint64(i+1)))
		gen, err := mockGenerator(engine, rule, col, src.total, rng)
		if err != nil {
			return nil, fmt.Errorf("字段 %.128q，%w", rule.Name, err)
		}
		src.values = append(src.values, gen)
	}
	for _, col := range columns {
		if _, missing := available[col.Name]; missing && !col.Nullable && col.Default == "" {
			return nil, fmt.Errorf("字段 %.128q 不允许 NULL 且无默认值，请设置生成规则", col.Name)
		}
	}
	return src, nil
}

func (s *mockSource) read() ([]*string, error) {
	if s.row == s.total {
		return nil, io.EOF
	}
	s.row++
	values := make([]*string, len(s.values))
	for i, generate := range s.values {
		if generate != nil {
			value := generate(s.row)
			values[i] = &value
		}
	}
	return values, nil
}

func mockGenerator(engine string, rule DatabaseMockColumn, col p.DBColumn, total int64, rng *rand.Rand) (mockValue, error) {
	value := rule.Value
	// Check the longest generated string before the first batch. In particular
	// a text prefix which fits a 5-row preview may overflow at row 1,000,000.
	checkWidth := func(length int) error {
		switch col.JDBCType {
		case 1, 12, -1, -15, -9, -16: // CHAR, VARCHAR and national/long variants
			if col.Size > 0 && length > col.Size {
				return fmt.Errorf("生成内容最长 %d 个字符，超过字段长度 %d", length, col.Size)
			}
		}
		return nil
	}
	switch rule.Kind {
	case "null":
		if !col.Nullable {
			return nil, errors.New("不允许 NULL")
		}
		return nil, nil
	case "constant":
		return func(int64) string { return value }, checkWidth(utf8.RuneCountInString(value))
	case "sequence":
		if value == "" {
			value = "1"
		}
		start, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || start > math.MaxInt64-(total-1) {
			return nil, errors.New("起点必须为整数且完整序列不能超出 64 位整数范围")
		}
		end := start + (total - 1)
		if err := mockNumberBounds(engine, col, start, end); err != nil {
			return nil, err
		}
		width := max(len(strconv.FormatInt(start, 10)), len(strconv.FormatInt(end, 10)))
		return func(n int64) string { return strconv.FormatInt(start+(n-1), 10) }, checkWidth(width)
	case "text":
		width := utf8.RuneCountInString(value) + len(strconv.FormatInt(total, 10))
		return func(n int64) string { return value + strconv.FormatInt(n, 10) }, checkWidth(width)
	case "integer", "decimal":
		return mockNumber(engine, rule, col, rng)
	case "boolean":
		return func(int64) string { return strconv.Itoa(rng.IntN(2)) }, nil
	case "date", "time", "datetime":
		layout := time.DateTime
		if rule.Kind == "date" {
			layout = time.DateOnly
		} else if rule.Kind == "time" {
			layout = time.TimeOnly
		}
		typ := strings.ToUpper(col.Type)
		if col.JDBCType == 2013 || col.JDBCType == 2014 || strings.Contains(typ, "WITH TIME ZONE") ||
			typ == "TIMESTAMPTZ" || typ == "TIMETZ" || typ == "DATETIMEOFFSET" {
			layout += "-07:00"
		}
		start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		return func(int64) string {
			return start.Add(time.Duration(rng.IntN(365*5*86400)) * time.Second).Format(layout)
		}, checkWidth(len(layout))
	case "uuid":
		return func(int64) string {
			var b [16]byte
			binary.BigEndian.PutUint64(b[:8], rng.Uint64())
			binary.BigEndian.PutUint64(b[8:], rng.Uint64())
			b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
			return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		}, checkWidth(36)
	case "email":
		return func(n int64) string {
			return "user" + strconv.FormatInt(n, 10) + "@example.test"
		}, checkWidth(len("user@example.test") + len(strconv.FormatInt(total, 10)))
	case "phone":
		return func(n int64) string { return strconv.FormatInt(13_000_000_000+n, 10) }, checkWidth(11)
	case "name":
		surnames := []rune("陈林李张王刘赵黄周杨郑孙徐方")
		given := []string{"安", "雨晴", "清风", "乐", "远", "欣然", "晓文", "宁", "明", "知夏", "子涵", "思源"}
		return func(int64) string {
			return string(surnames[rng.IntN(len(surnames))]) + given[rng.IntN(len(given))]
		}, checkWidth(3)
	default:
		return nil, errors.New("未知生成规则")
	}
}

// Check the entire sequence or random range up front. Discovering a small
// numeric target only after several successful commits is expensive to undo.
func mockNumberBounds(engine string, col p.DBColumn, low, high int64) error {
	unsigned := strings.Contains(strings.ToUpper(col.Type), "UNSIGNED") || engine == "sqlserver" && col.JDBCType == -6
	if unsigned && low < 0 {
		return errors.New("无符号字段不能写入负数")
	}
	var bits int
	switch col.JDBCType {
	case -6:
		bits = 8
	case 5:
		bits = 16
	case 4:
		bits = 32
		if strings.HasPrefix(strings.ToUpper(col.Type), "MEDIUMINT") {
			bits = 24
		}
	case 2, 3: // NUMERIC, DECIMAL
		if col.Scale != nil && *col.Scale >= 0 && col.Size > 0 {
			digits := max(0, col.Size-*col.Scale)
			if digits < 19 {
				limit := int64(math.Pow10(digits))
				if low <= -limit || high >= limit {
					return fmt.Errorf("生成值超出字段精度，整数部分最多 %d 位", digits)
				}
			}
		}
		return nil
	default:
		return nil
	}
	minimum, maximum := -int64(1)<<(bits-1), int64(1)<<(bits-1)-1
	if unsigned {
		minimum, maximum = 0, int64(1)<<bits-1
	}
	if low < minimum || high > maximum {
		return fmt.Errorf("生成值超出字段范围 %d 至 %d", minimum, maximum)
	}
	return nil
}

func mockNumber(engine string, rule DatabaseMockColumn, col p.DBColumn, rng *rand.Rand) (mockValue, error) {
	value := rule.Value
	if value == "" {
		value = "0,100"
	}
	a, b, _ := strings.Cut(value, ",")
	low, first := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	high, last := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	if first != nil || last != nil || low > high {
		return nil, errors.New("请填写整数下限,上限，例如 0,100")
	}
	if err := mockNumberBounds(engine, col, low, high); err != nil {
		return nil, err
	}
	scale := 0
	if rule.Kind == "decimal" {
		scale = 2
		if col.Scale != nil && *col.Scale >= 0 {
			scale = min(6, *col.Scale)
		}
	}
	// Work in fixed-point units so a DECIMAL never passes through float64.
	factor := int64(math.Pow10(scale))
	if low < math.MinInt64/factor || high > math.MaxInt64/factor || uint64(high)-uint64(low) >= uint64(math.MaxInt64/factor) {
		return nil, errors.New("随机数范围过大，请缩小上下限")
	}
	width := (high-low)*factor + 1
	return func(int64) string {
		v := low*factor + rng.Int64N(width)
		if scale == 0 {
			return strconv.FormatInt(v, 10)
		}
		sign := ""
		if v < 0 {
			sign, v = "-", -v
		}
		return fmt.Sprintf("%s%d.%0*d", sign, v/factor, scale, v%factor)
	}, nil
}
