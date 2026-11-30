package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
)

var version = "0.1.0"

func main() {
	if len(os.Args) == 2 && os.Args[1] == agentruntime.SupervisorArgument {
		os.Exit(agentruntime.SuperviseProcess())
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	userConfig, err := os.UserConfigDir()
	if err != nil && os.Getenv("BUILD_STUDIO_AGENT_HOME") == "" {
		return err
	}
	defaultRoot := os.Getenv("BUILD_STUDIO_AGENT_HOME")
	if defaultRoot == "" {
		defaultRoot = filepath.Join(userConfig, "BuildStudioAgent")
	}
	root := flag.String("home", defaultRoot, "Agent data directory")
	configPath := flag.String("config", "", "Configuration file (default: <home>/agent.json)")
	pair := flag.Bool("pair", false, "Register using BUILD_STUDIO_AGENT_PAIR_CODE and exit")
	service := flag.Bool("service", false, "Run under Windows Service Control Manager")
	showVersion := flag.Bool("version", false, "Print Agent version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *pair && *service {
		return fmt.Errorf("pair the Agent before starting its service")
	}
	if *configPath == "" {
		*configPath = filepath.Join(*root, "agent.json")
	}
	var config agentruntime.Config
	if err := agentwire.ReadJSON(*configPath, &config); err != nil {
		return fmt.Errorf("read Agent configuration: %w", err)
	}
	config.SuperviseProcesses = true
	code := os.Getenv("BUILD_STUDIO_AGENT_PAIR_CODE")
	_ = os.Unsetenv("BUILD_STUDIO_AGENT_PAIR_CODE")
	start := func(ctx context.Context) error {
		agent, err := agentruntime.Open(*root, version, config)
		if err != nil {
			return err
		}
		defer agent.Close()
		if *pair {
			return agent.Pair(ctx, code)
		}
		return agent.Run(ctx, "")
	}
	if *service {
		return runService(start)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return start(ctx)
}
