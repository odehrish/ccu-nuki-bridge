package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

var version = "1.0.0"

func main() {
	cfgPath := flag.String("config", "/usr/local/addons/nukibridge/config.json", "Konfigurationsdatei")
	rpcAddr := flag.String("rpc", "127.0.0.1:2062", "Adresse fuer die Logikschicht (XML-RPC)")
	apiAddr := flag.String("api", "127.0.0.1:2063", "Adresse fuer die Oberflaeche")
	rega := flag.String("rega", "", "URL von rega.exe (Standard: 127.0.0.1:8183, dann 8181)")
	discover := flag.String("discover", "", "Adresse der Bridge-Suche (nur fuer Tests)")
	web := flag.String("web", "", "Adresse von Nuki Web (nur fuer Tests)")
	showVersion := flag.Bool("version", false, "Version ausgeben")
	logPath := flag.String("log", "", "Protokolldatei (Standard: Ausgabe auf stdout)")
	flag.Parse()
	if *showVersion {
		println(version)
		return
	}
	if *rega != "" {
		regaURLs = []string{*rega}
	}
	if *discover != "" {
		discoverURL = *discover
	}
	if *web != "" {
		webBase = *web
	}
	log.SetFlags(log.LstdFlags)
	log.SetOutput(os.Stdout)
	if *logPath != "" {
		log.SetOutput(&logFile{path: *logPath})
	}

	cfg := loadConfig(*cfgPath)
	a := newApp(cfg)
	a.Start()

	go func() {
		srv := &http.Server{Addr: *apiAddr, Handler: http.HandlerFunc(a.ServeAPI), ReadTimeout: 60 * time.Second}
		log.Fatal(srv.ListenAndServe())
	}()
	log.Printf("CCU Nuki Bridge %s: %d Geraete, Schnittstelle %s", version, len(cfg.Devices), *rpcAddr)
	srv := &http.Server{Addr: *rpcAddr, Handler: a.hm, ReadTimeout: 60 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// Protokoll mit Groessenbegrenzung (die CCU hat wenig Platz unter /var/log)
type logFile struct {
	path string
	mu   sync.Mutex
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if st, err := os.Stat(l.path); err == nil && st.Size() > 512*1024 {
		os.Rename(l.path, l.path+".old")
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return len(p), nil
	}
	defer f.Close()
	return f.Write(p)
}
