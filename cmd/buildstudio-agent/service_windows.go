package main

import (
	"context"
	"log"

	"golang.org/x/sys/windows/svc"
)

type windowsAgentService struct {
	run func(context.Context) error
}

func runService(run func(context.Context) error) error {
	return svc.Run("BuildStudioAgent", windowsAgentService{run: run})
}

func (s windowsAgentService) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	status <- svc.Status{State: svc.StartPending}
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
				requests = nil
			} else if req.Cmd == svc.Interrogate {
				status <- current
			}
		}
	}
}
