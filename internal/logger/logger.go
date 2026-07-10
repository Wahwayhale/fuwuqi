package logger

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
)

type Logger struct {
	infoLog  *log.Logger
	errorLog *log.Logger
	file     *os.File
}

func New(logDir string) (*Logger, error) {
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}

	logFile := filepath.Join(logDir, fmt.Sprintf("homeserv_%s.log", time.Now().Format("20060102")))
	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}

	mw := io.MultiWriter(os.Stdout, f)

	return &Logger{
		infoLog:  log.New(mw, "[INFO]  ", log.Ldate|log.Ltime|log.Lshortfile),
		errorLog: log.New(mw, "[ERROR] ", log.Ldate|log.Ltime|log.Lshortfile),
		file:     f,
	}, nil
}

func (l *Logger) Info(format string, v ...any) {
	l.infoLog.Output(2, fmt.Sprintf(format, v...))
}

func (l *Logger) Error(format string, v ...any) {
	l.errorLog.Output(2, fmt.Sprintf(format, v...))
}

func (l *Logger) Close() {
	if l.file != nil {
		l.file.Close()
	}
}