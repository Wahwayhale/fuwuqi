package main

import (
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/homeserv/homeserv/internal/api"
	"github.com/homeserv/homeserv/internal/config"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/logger"
	"github.com/homeserv/homeserv/internal/resource"
	"github.com/homeserv/homeserv/internal/tray"
	"github.com/homeserv/homeserv/internal/wsl"
	ui "github.com/homeserv/homeserv/ui"
	webview "github.com/jchv/go-webview2"
)

func main() {
	cfg := config.Load()

	for i, arg := range os.Args[1:] {
		switch arg {
		case "--dev":
			cfg.DevMode = true
		case "--port":
			if i+1 < len(os.Args) {
				fmt.Sscanf(os.Args[i+2], "%d", &cfg.APIPort)
			}
		}
	}

	if err := cfg.EnsureDirs(); err != nil {
		fmt.Fprintf(os.Stderr, "create directories failed: %v\n", err)
		os.Exit(1)
	}

	log, err := logger.New(cfg.LogDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger failed: %v\n", err)
		os.Exit(1)
	}
	defer log.Close()

	log.Info("HomeServ starting...")
	log.Info("Data directory: %s", cfg.DataDir)

	db, err := database.Open(cfg.DBPath)
	if err != nil {
		log.Error("open database failed: %v", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Migrate(); err != nil {
		log.Error("database migration failed: %v", err)
		os.Exit(1)
	}
	log.Info("Database migrated successfully")

	wslMgr := wsl.NewManager()
	log.Info("WSL2 available: %v, dist exists: %v", wslMgr.IsAvailable(), wslMgr.DistExists())

	srv := api.NewServer(db, wslMgr)

	healthChecker := resource.NewHealthChecker(wslMgr, db)
	healthChecker.Start(30 * time.Second)
	log.Info("Health checker started (30s interval)")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Error("listen failed: %v", err)
		os.Exit(1)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	log.Info("API server listening on 127.0.0.1:%d", port)

	mux := http.NewServeMux()
	mux.Handle("/api/", srv)

	distFS, err := fs.Sub(ui.DistFS, "dist")
	if err == nil {
		spaFS := &spaHandler{fs: http.FileServer(http.FS(distFS))}
		mux.Handle("/", spaFS)
		log.Info("Serving embedded UI")
	} else {
		uiDir := "ui/dist"
		if _, statErr := os.Stat(uiDir); statErr == nil {
			mux.Handle("/", http.FileServer(http.Dir(uiDir)))
			log.Info("Serving UI from %s", uiDir)
		}
	}

	go func() {
		if err := http.Serve(listener, mux); err != nil {
			log.Error("server error: %v", err)
		}
	}()

	apiURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	log.Info("HomeServ is ready! %s", apiURL)

	t := tray.NewTray("HomeServ")
	t.AddItem("打开 HomeServ", func() {
		openBrowser(apiURL)
	})
	t.AddItem("退出", func() {
		t.Quit()
	})

	if err := t.Run(); err != nil {
		log.Error("tray init failed: %v", err)
	}

	w := webview.New(true)
	defer w.Destroy()
	w.SetTitle("HomeServ")
	w.SetSize(1200, 800, webview.HintNone)
	w.Navigate(apiURL)
	w.Run()

	<-t.QuitCh()
	log.Info("HomeServ stopped")
}

func openBrowser(url string) {
	exec.Command("cmd", "/c", "start", url).Start()
}

type spaHandler struct {
	fs http.Handler
}

func (h *spaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path != "/" && !hasExt(path) {
		r.URL.Path = "/"
	}
	h.fs.ServeHTTP(w, r)
}

func hasExt(path string) bool {
	for _, ext := range []string{".html", ".js", ".css", ".map", ".ico", ".png", ".jpg", ".svg", ".woff", ".woff2", ".ttf"} {
		if len(path) >= len(ext) && path[len(path)-len(ext):] == ext {
			return true
		}
	}
	return false
}
