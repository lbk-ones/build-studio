package studio

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gogf/gf/v2/database/gdb"
)

const defaultTagID = "dev"

var tagCode = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,15}$`)

func (s *Studio) PipelineTags() ([]PipelineTag, error) {
	rows, err := s.db.Model("pipeline_tag").Fields("id,name,code").OrderAsc("rowid").All()
	if err != nil {
		return nil, err
	}
	tags := make([]PipelineTag, 0, len(rows))
	for _, row := range rows {
		tags = append(tags, PipelineTag{
			ID:   row["id"].String(),
			Name: row["name"].String(),
			Code: row["code"].String(),
		})
	}
	return tags, nil
}

// pipelineTag 按 ID 查询标签的名称和标识，供预览记录标签并展开相关变量。标签缺失时返回错误。
func pipelineTag(db modeler, tagID string) (PipelineTag, error) {
	row, err := db.Model("pipeline_tag").Where("id", tagID).One()
	if err != nil {
		return PipelineTag{}, err
	}
	if row.IsEmpty() {
		return PipelineTag{}, fmt.Errorf("标签不存在，请重新选择")
	}
	return PipelineTag{
		ID:   row["id"].String(),
		Name: row["name"].String(),
		Code: row["code"].String(),
	}, nil
}

func (s *Studio) SavePipelineTag(tag PipelineTag) (PipelineTag, error) {
	tag.Name = strings.TrimSpace(tag.Name)
	tag.Code = strings.ToLower(strings.TrimSpace(tag.Code))
	if tag.Name == "" || utf8.RuneCountInString(tag.Name) > 40 || strings.ContainsAny(tag.Name, "\r\n\x00") {
		return tag, fmt.Errorf("请输入有效标签名称（最多 40 字符）")
	}
	if !tagCode.MatchString(tag.Code) {
		return tag, fmt.Errorf("标签标识须以字母开头，最多 16 个字符，可包含字母、数字、短横线和下划线")
	}
	model := s.db.Model("pipeline_tag")
	data := gdb.Map{"name": tag.Name, "code": tag.Code}
	var err error
	if tag.ID == "" {
		tag.ID = id()
		data["id"] = tag.ID
		_, err = model.Insert(data)
	} else {
		result, updateErr := model.Where("id", tag.ID).Update(data)
		err = updateErr
		if err == nil {
			var count int64
			count, err = result.RowsAffected()
			if err == nil && count == 0 {
				return tag, fmt.Errorf("标签不存在")
			}
		}
	}
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: pipeline_tag.code") {
			return tag, fmt.Errorf("标签标识 %s 已存在", tag.Code)
		}
		return tag, err
	}
	s.changed()
	return tag, nil
}

func (s *Studio) DeletePipelineTag(tagID string) error {
	if tagID == defaultTagID {
		return fmt.Errorf("开发标签是默认标签，可以编辑，不能删除")
	}
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		count, err := pipelineVersions(tx).Where("json_extract(pv.definition, '$.tagId') = ?", tagID).Count()
		if err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("请先为使用此标签的 %d 条流水线更换标签", count)
		}
		_, err = tx.Model("pipeline_tag").Where("id", tagID).Delete()
		return err
	})
	if err == nil {
		s.changed()
	}
	return err
}
