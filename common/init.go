package common

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/logger"
)

var (
	Port         = flag.Int("port", 3011, "the listening port")
	PrintVersion = flag.Bool("version", false, "print version and exit")
	PrintHelp    = flag.Bool("help", false, "print help and exit")
	LogDir       = flag.String("log-dir", "./logs", "specify the log directory")
	ConfigPath   = flag.String("config", "./config.yaml", "path to the YAML config file")
	RunMode      = flag.String("mode", string(config.RuntimeModeCluster), "runtime mode: cluster, migrate, api, worker, or gateway")
)

func printHelp() {
	fmt.Println("Router " + Version + " - All in router service for OpenAI API.")
	fmt.Println("Copyright (C) 2023 JustSong. All rights reserved.")
	fmt.Println("GitHub: https://github.com/yeying-community/router")
	fmt.Println("Usage: router [--mode cluster|migrate|api|worker|gateway] [--config <config file>] [--port <port>] [--log-dir <log directory>] [--version] [--help]")
}

func Init() {
	flag.Parse()

	if *PrintVersion {
		fmt.Println(Version)
		os.Exit(0)
	}

	if *PrintHelp {
		printHelp()
		os.Exit(0)
	}

	runtimeMode, err := parseRuntimeMode(*RunMode)
	if err != nil {
		log.Fatal(err)
	}
	if runtimeMode == config.RuntimeModeGateway && !isFlagPassed("config") {
		*ConfigPath = "./config.gateway.yaml"
	}
	appConfig, err := loadAppConfig(*ConfigPath, runtimeMode)
	if err != nil {
		log.Fatal(err)
	}
	if err = ApplyAppConfigForMode(appConfig, isFlagPassed("port"), isFlagPassed("log-dir"), runtimeMode); err != nil {
		log.Fatal(err)
	}

	if *LogDir != "" {
		*LogDir, err = filepath.Abs(*LogDir)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := os.Stat(*LogDir); os.IsNotExist(err) {
			err = os.MkdirAll(*LogDir, 0777)
			if err != nil {
				log.Fatal(err)
			}
		}
		logger.LogDir = *LogDir
	}
}

func parseRuntimeMode(raw string) (config.RuntimeMode, error) {
	mode := config.RuntimeMode(strings.ToLower(strings.TrimSpace(raw)))
	switch mode {
	case config.RuntimeModeCluster, config.RuntimeModeMigrate, config.RuntimeModeAPI, config.RuntimeModeWorker, config.RuntimeModeGateway:
		return mode, nil
	default:
		return "", fmt.Errorf("invalid --mode %q: want cluster, migrate, api, worker, or gateway", raw)
	}
}

func isFlagPassed(name string) bool {
	visited := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			visited = true
		}
	})
	return visited
}
