package studio

import (
	"errors"
	"fmt"
	"strings"

	p "build-studio/pkg/agentprotocol"
)

type databaseImportValidator struct {
	index int
	col   p.DBColumn
	check func(p.DBColumn, string) error
}

type databaseImportValidators []databaseImportValidator

// Build once from the live target metadata. Mapping indexes refer to file
// fields, so skipped and reordered fields do not shift the validation rules.
func databaseImportChecks(engine string, columns []p.DBColumn, mapping []string) databaseImportValidators {
	gauss := engine == "opengauss" || engine == "gaussdb"
	if !gauss && engine != "dm" {
		return nil
	}
	known := make(map[string]databaseImportValidator)
	for _, col := range columns {
		var check func(p.DBColumn, string) error
		if col.Scale != nil {
			switch col.JDBCType {
			case 92, 93, 2013, 2014:
				check = validateDatabaseImportScale
			}
		}
		if gauss {
			switch strings.ToUpper(strings.TrimSpace(col.Type)) {
			case "BIT", "VARBIT", "BIT VARYING":
				check = validateGaussImportBits
			case "DATEA":
				// GaussDB DATEA has its own parser for era suffixes.
				check = nil
			}
		}
		if check != nil {
			known[col.Name] = databaseImportValidator{col: col, check: check}
		}
	}
	var checks databaseImportValidators
	for i, name := range mapping {
		if v, ok := known[name]; ok && name != "" {
			v.index = i
			checks = append(checks, v)
		}
	}
	return checks
}

// DM8 and Gauss servers round excess fractional seconds during a successful
// insert. Check all rows, allowing extra trailing zeroes. The JDBC binder
// remains responsible for date, time and offset syntax.
func validateDatabaseImportScale(col p.DBColumn, value string) error {
	switch col.JDBCType {
	case 92, 93, 2013, 2014: // TIME, TIMESTAMP and their offset variants
	default:
		return nil
	}
	if col.Scale == nil || *col.Scale < 0 || *col.Scale >= 9 {
		return nil
	}
	_, part, fractional := strings.Cut(value, ".")
	if !fractional {
		return nil
	}
	for i := 0; i < len(part) && part[i] >= '0' && part[i] <= '9'; i++ {
		if i >= *col.Scale && part[i] != '0' {
			return fmt.Errorf("时间小数超过目标列的 %d 位精度", *col.Scale)
		}
	}
	return nil
}

func (checks databaseImportValidators) validate(row []*string, number int64) error {
	for _, v := range checks {
		if value := row[v.index]; value != nil {
			if err := v.check(v.col, *value); err != nil {
				return fmt.Errorf("数据第 %d 行，列 %.128q: %w", number, v.col.Name, err)
			}
		}
	}
	return nil
}

// Dolphin can silently pad or truncate a bit string during assignment. The
// JDBC bind only carries the base type, so check the declared width here.
func validateGaussImportBits(col p.DBColumn, value string) error {
	if len(strings.Trim(value, "01")) != 0 {
		return errors.New("位串只能包含 0 和 1")
	}
	if col.Size > 0 {
		if strings.EqualFold(strings.TrimSpace(col.Type), "BIT") {
			if len(value) != col.Size {
				return fmt.Errorf("BIT(%d) 必须恰好包含 %d 位", col.Size, col.Size)
			}
		} else if len(value) > col.Size {
			return fmt.Errorf("变长位串最多允许 %d 位", col.Size)
		}
	}
	return nil
}
