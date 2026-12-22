package agentprotocol

import "fmt"

// Zero values keep existing connection profiles on the defaults.
type DBPoolSettings struct {
	MaxConnections    int  `json:"maxConnections,omitempty"`
	IdleMinutes       int  `json:"idleMinutes,omitempty"`
	AcquireSeconds    int  `json:"acquireSeconds,omitempty"`
	ValidationSeconds int  `json:"validationSeconds,omitempty"`
	CancelSeconds     int  `json:"cancelSeconds,omitempty"`
	DisableReconnect  bool `json:"disableReconnect,omitempty"`
}

func (s DBPoolSettings) Effective() DBPoolSettings {
	if s.MaxConnections == 0 {
		s.MaxConnections = 5
	}
	if s.IdleMinutes == 0 {
		s.IdleMinutes = 5
	}
	if s.AcquireSeconds == 0 {
		s.AcquireSeconds = 10
	}
	if s.ValidationSeconds == 0 {
		s.ValidationSeconds = 3
	}
	if s.CancelSeconds == 0 {
		s.CancelSeconds = 10
	}
	return s
}

func (s DBPoolSettings) Validate() error {
	s = s.Effective()
	for _, v := range []struct {
		name       string
		value, max int
	}{
		{"最大连接数", s.MaxConnections, 12}, {"连接空闲分钟", s.IdleMinutes, 60},
		{"获取连接等待秒数", s.AcquireSeconds, 60}, {"连接检测秒数", s.ValidationSeconds, 10},
		{"取消等待秒数", s.CancelSeconds, 60},
	} {
		if v.value < 1 || v.value > v.max {
			return fmt.Errorf("%s应在 1 到 %d 之间", v.name, v.max)
		}
	}
	return nil
}

// DBConnectionInfo is returned on demand only to the owning workspace.
type DBConnectionInfo struct {
	WorkerID      string `json:"workerId"`
	Lane          string `json:"lane"`
	Label         string `json:"label"`
	OperationID   string `json:"operationId"`
	SQL           string `json:"sql"`
	ServerID      string `json:"serverId"`
	Busy          bool   `json:"busy"`
	InTransaction bool   `json:"inTransaction"`
	Cursors       int    `json:"cursors"`
	ElapsedMS     int64  `json:"elapsedMs"`
	LastActive    int64  `json:"lastActive"`
	CreatedAt     int64  `json:"createdAt"`
	Stopping      bool   `json:"stopping"`
}
