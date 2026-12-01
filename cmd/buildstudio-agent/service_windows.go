package main

import (
	"context"
	"log"

	"golang.org/x/sys/windows/svc"
)

// windowsAgentService 将 Windows 服务控制管理器的请求转交给 Agent。
type windowsAgentService struct {
	// run 启动 Agent，在传入的上下文被取消后收尾并返回。
	run func(context.Context) error
}

// runService 以 BuildStudioAgent 为服务名注册 run 回调并进入服务循环。
func runService(run func(context.Context) error) error {
	return svc.Run("BuildStudioAgent", windowsAgentService{run: run})
}

// Execute 接收服务控制请求并向 Windows 上报状态。
// 首个参数是服务管理器传入的启动参数，Agent 已在入口解析自己的命令行参数。
// requests 提供停止、关机和状态查询请求，status 用于报告服务状态。
// 返回值依次表示是否使用服务专用退出码以及退出码本身。
func (s windowsAgentService) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	status <- svc.Status{State: svc.StartPending}
	// Agent 在后台运行，让服务循环仍可及时接收控制请求。
	done := make(chan error, 1)
	go func() { done <- s.run(ctx) }()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- current
	for {
		select {
		case err := <-done:
			if err != nil {
				log.Printf("Agent service: %v", err)
				return true, 1
			}
			return false, 0
		case req, open := <-requests:
			if !open || req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
				current = svc.Status{State: svc.StopPending}
				status <- current
				stop()
				// 停止后只等待 Agent 收尾，避免反复接收请求或读取已关闭的通道。
				requests = nil
			} else if req.Cmd == svc.Interrogate {
				status <- current
			}
		}
	}
}
