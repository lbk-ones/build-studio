package studio

func (s *Studio) PipelineHistory(pipelineID string) ([]Pipeline, error) {
	return listJSON[Pipeline](s.db.Model("pipeline_version").Where("id", pipelineID).OrderDesc("version"), "definition")
}

// RestorePipelineVersion 将所选历史配置保存为新版本，并检测期间发生的并发保存。
func (s *Studio) RestorePipelineVersion(pipelineID string, version, currentVersion int) (Pipeline, error) {
	historical, err := readJSON[Pipeline](s.db.Model("pipeline_version").Where("id", pipelineID).Where("version", version), "definition")
	if err != nil {
		return historical, err
	}
	historical.Version = currentVersion
	return s.SavePipeline(historical)
}
