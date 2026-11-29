package studio

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/gogf/gf/v2/database/gdb"
)

var globalVariableName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (s *Studio) GlobalVariables(ctx context.Context) ([]GlobalVariable, error) {
	rows, err := s.db.Model("global_variable").Ctx(ctx).OrderAsc("rowid").All()
	if err != nil {
		return nil, err
	}
	variables := make([]GlobalVariable, 0, len(rows))
	for _, row := range rows {
		variables = append(variables, GlobalVariable{
			ID:        row["id"].String(),
			Name:      row["name"].String(),
			Value:     row["value"].String(),
			ValueType: row["value_type"].String(),
		})
	}
	return variables, nil
}

func (s *Studio) SaveGlobalVariable(ctx context.Context, variable GlobalVariable) (GlobalVariable, error) {
	variable.Name = strings.TrimSpace(variable.Name)
	if !globalVariableName.MatchString(variable.Name) {
		return variable, fmt.Errorf("变量名称只能包含英文字母、数字、下划线、点和短横线")
	}
	variable.ValueType = strings.TrimSpace(variable.ValueType)
	if variable.ValueType == "" {
		variable.ValueType = "text"
	}
	model := s.db.Model("global_variable").Ctx(ctx)
	data := gdb.Map{"name": variable.Name, "value": variable.Value, "value_type": variable.ValueType}
	var result sql.Result
	var err error
	if variable.ID == "" {
		variable.ID = id()
		data["id"] = variable.ID
		result, err = model.Insert(data)
	} else {
		result, err = model.Where("id", variable.ID).Update(data)
	}
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: global_variable.name") {
			return variable, fmt.Errorf("变量名称 %s 已存在", variable.Name)
		}
		return variable, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return variable, err
	}
	if count == 0 {
		return variable, fmt.Errorf("变量不存在")
	}
	s.changed()
	return variable, nil
}

func (s *Studio) DeleteGlobalVariable(ctx context.Context, id string) error {
	_, err := s.db.Model("global_variable").Ctx(ctx).Where("id", id).Delete()
	if err == nil {
		s.changed()
	}
	return err
}
