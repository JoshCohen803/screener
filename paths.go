package main

import (
	"os"
	"path/filepath"
	"runtime"
)

var Version = "0.3.2"

type Paths struct {
	InstallDir     string
	EngineDir      string
	DataDir        string
	SettingsFile   string
	EngineConf     string
	EngineLogs     string
	EngineDB       string
	Logs           string
	TestRecordings string
}

func DefaultPaths() Paths {
	exe, _ := os.Executable()
	inst := filepath.Dir(exe)
	data := os.Getenv("SCREENER_DATA")
	if data == "" {
		if runtime.GOOS == "windows" {
			pd := os.Getenv("ProgramData")
			if pd == "" {
				pd = `C:\ProgramData`
			}
			data = filepath.Join(pd, "Screener")
		} else {
			data = filepath.Join(inst, "data")
		}
	}
	eng := os.Getenv("SCREENER_ENGINE")
	if eng == "" {
		eng = filepath.Join(inst, "engine")
	}
	return Paths{
		InstallDir:     inst,
		EngineDir:      eng,
		DataDir:        data,
		SettingsFile:   filepath.Join(data, "settings.json"),
		EngineConf:     filepath.Join(data, "engine", "conf"),
		EngineDB:       filepath.Join(data, "engine", "db"),
		EngineLogs:     filepath.Join(data, "logs", "engine"),
		Logs:           filepath.Join(data, "logs"),
		TestRecordings: filepath.Join(data, "test-recordings"),
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
