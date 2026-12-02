// Video Security Lookup: a friendly front door to Blue Iris for finding and exporting footage.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var version = "0.2.1" // set the release number here; build.sh reads it

//go:embed web
var webFS embed.FS

type App struct {
	mu     sync.RWMutex
	cfg    Settings
	source Source
	store  *Store

	camMu    sync.Mutex
	camCache map[string]string
	camAt    time.Time

	jobsMu sync.Mutex
	jobs   map[string]*exportJob // running or last finished export, by incident ID
}

func (a *App) settings() Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

func sourceFor(s Settings) Source {
	if s.Mode == "blueiris" {
		return newBlueIrisSource(s.BlueIrisURL, s.BlueIrisUser, s.BlueIrisPass)
	}
	return newDemoSource()
}

func newApp(s Settings) (*App, error) {
	st, err := openStore(s.ExportRoot)
	if err != nil {
		return nil, fmt.Errorf("can't open export folder %s: %w", s.ExportRoot, err)
	}
	return &App{cfg: s, source: sourceFor(s), store: st}, nil
}

// cameraNames maps Blue Iris short names to display names (cached for 5 minutes).
func (a *App) cameraNames(ctx context.Context) map[string]string {
	a.camMu.Lock()
	defer a.camMu.Unlock()
	if a.camCache != nil && time.Since(a.camAt) < 5*time.Minute {
		return a.camCache
	}
	m := map[string]string{}
	if cams, err := a.source.Cameras(ctx); err == nil {
		for _, c := range cams {
			if c.Name == "" {
				c.Name = c.ID
			}
			m[c.ID] = c.Name
		}
		a.camCache, a.camAt = m, time.Now()
	}
	return m
}

func main() {
	port := flag.Int("port", 8765, "local port for the app page")
	noBrowser := flag.Bool("no-browser", false, "don't open the browser")
	demo := flag.Bool("demo", false, "force demo mode (fake cameras)")
	exports := flag.String("exports", "", "use this exports folder instead of the saved setting")
	webDir := flag.String("webdir", "", "developers: serve the page files from this folder instead of the built-in copy")
	afterUpdate := flag.Bool("after-update", false, "started by the in-app updater (waits for the old copy to close)")
	flag.Parse()

	s := loadSettings()
	if *demo {
		s.Mode = "demo"
	}
	if *exports != "" {
		s.ExportRoot = *exports
	}

	if flag.Arg(0) == "cleanup" {
		os.Exit(runCleanupCommand(s))
	}

	setupLogging()
	keepConsoleFromFreezing()
	log.Printf("starting Video Security Lookup %s (%s mode), exports in %s", version, s.Mode, s.ExportRoot)
	app, err := newApp(s)
	if err != nil {
		log.Fatal(err)
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/", *port)
	// Listen on loopback only: no other device on the network can reach this page.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if *afterUpdate {
		// The old version is closing; wait for it to let go of the port.
		for i := 0; err != nil && i < 40; i++ {
			time.Sleep(500 * time.Millisecond)
			ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
		}
		*noBrowser = true // the page that started the update reloads itself
	}
	if err != nil {
		// Probably already running: just bring up the page.
		fmt.Println("Video Security Lookup seems to be running already; opening", url)
		if !*noBrowser {
			_ = openPath(url)
		}
		return
	}

	removeOldExe()
	safeGo("startup checks", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		checkUpdate(ctx, false)
		checkClock(ctx)
		if n, err := app.runCleanup(ctx); n > 0 || err != nil {
			log.Printf("startup cleanup: %d incident(s) cleaned, err=%v", n, err)
		}
	})

	sub, _ := fs.Sub(webFS, "web")
	if *webDir != "" {
		sub = os.DirFS(*webDir)
	}
	srv := &http.Server{Handler: app.routes(http.FileServer(http.FS(sub))), ReadHeaderTimeout: 10 * time.Second,
		ErrorLog: log.Default()} // a crashed page request is logged; the app keeps running
	fmt.Printf("Video Security Lookup %s (%s mode)\nOpen %s\nExports: %s\nLog: %s\n\n"+
		"Keep this window open while using the app (you can minimize it).\nClosing it stops the app and any export in progress.\n\n",
		version, s.Mode, url, s.ExportRoot, logPath())
	if !*noBrowser {
		go func() { time.Sleep(400 * time.Millisecond); _ = openPath(url) }()
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// runCleanupCommand is what the weekly scheduled task runs. It logs to cleanup.log and exits.
func runCleanupCommand(s Settings) int {
	_ = os.MkdirAll(configDir(), 0o700)
	lf, err := os.OpenFile(filepath.Join(configDir(), "cleanup.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		log.SetOutput(lf)
		defer lf.Close()
	}
	app, err := newApp(s)
	if err != nil {
		log.Printf("cleanup: %v", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	n, err := app.runCleanup(ctx)
	log.Printf("cleanup: %d incident(s) cleaned, err=%v", n, err)
	if err != nil {
		return 1
	}
	return 0
}
