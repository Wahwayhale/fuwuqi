package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	DataDir    string
	DBPath     string
	LogDir     string
	APIPort    int
	DevMode    bool
	WSL2Dist   string
}

func Load() *Config {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		home, _ := os.UserHomeDir()
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	dataDir := filepath.Join(appData, "HomeServ")

	return &Config{
		DataDir:  dataDir,
		DBPath:   filepath.Join(dataDir, "data", "homeserv.db"),
		LogDir:   filepath.Join(dataDir, "logs"),
		APIPort:  0,
		DevMode:  false,
		WSL2Dist: "HomeServ",
	}
}

func (c *Config) EnsureDirs() error {
	dirs := []string{
		c.DataDir,
		filepath.Dir(c.DBPath),
		c.LogDir,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return err
		}
	}
	return nil
}