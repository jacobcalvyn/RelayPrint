package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"relayprint/services/agent/internal/api"
	"relayprint/services/agent/internal/buildinfo"
	"relayprint/services/agent/internal/discovery"
	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/logging"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/networkdiag"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/store"
)

func main() {
	versionFlag := flag.Bool("version", false, "print build metadata and exit")
	localPort := flag.Int("local-port", 0, "loopback control port; zero selects an available port")
	lanPort := flag.Int("lan-port", discovery.DefaultLANPort, "LAN service port; zero selects an available development port")
	ippProxyPort := flag.Int("ipp-proxy-port", api.DefaultIPPProxyPort, "loopback IPP bridge port; zero selects an available development port")
	dataDir := flag.String("data-dir", defaultDataDir(), "agent data directory")
	logDir := flag.String("log-dir", "", "diagnostic log directory; defaults to <data-dir>/logs")
	localNetworkDeclared := flag.Bool("local-network-permission-declared", false, "the desktop bundle declares local network access")
	demo := flag.Bool("demo", false, "seed explicit visual-development data")
	devToken := flag.String("dev-token", "", "fixed local token for browser development only")
	networkScopeFlag := flag.String("network-scope", "auto", "network exposure: auto, lan, or loopback")
	flag.Parse()
	if *versionFlag {
		encoded, _ := json.Marshal(buildinfo.Current())
		fmt.Println(string(encoded))
		return
	}
	fatalIf(validateLANPort(*lanPort))
	fatalIf(validateLoopbackPort(*ippProxyPort))
	networkScope, err := resolveNetworkScope(*networkScopeFlag, *demo, *devToken)
	fatalIf(err)

	log.SetPrefix("relayprint-agent: ")
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if *logDir == "" {
		*logDir = filepath.Join(*dataDir, "logs")
	}
	logWriter, err := logging.Open(filepath.Join(*logDir, "agent.log"), 5*1024*1024, 3)
	if err != nil {
		fmt.Fprintf(os.Stderr, "relayprint-agent: persistent logging unavailable: %v\n", err)
	} else {
		defer logWriter.Close()
		log.SetOutput(io.MultiWriter(os.Stderr, logWriter))
	}
	build := buildinfo.Current()
	log.Printf("event=agent_start version=%s commit=%s protocol=%d os=%s arch=%s pid=%d", build.Version, build.Commit, build.ProtocolVersion, runtime.GOOS, runtime.GOARCH, os.Getpid())
	log.Printf("event=agent_network_scope scope=%s requested=%s demo=%t dev_token=%t", networkScope, *networkScopeFlag, *demo, *devToken != "")

	dataStore, err := store.Open(filepath.Join(*dataDir, "relayprint.db"))
	fatalIf(err)
	defer dataStore.Close()

	hostname, err := os.Hostname()
	fatalIf(err)
	ownerName := hostname
	if current, err := user.Current(); err == nil && current.Name != "" {
		ownerName = current.Name
	}
	self, err := dataStore.EnsureSelf(ownerName, hostname)
	fatalIf(err)
	lanCertificate, err := dataStore.TLSCertificate(self)
	fatalIf(err)
	pruned, err := dataStore.PruneStaleDiscovered(time.Now().UTC())
	fatalIf(err)
	log.Printf("event=stale_devices_pruned count=%d", pruned)

	system := platform.New()
	refresh := func() error {
		printers, err := system.ListPrinters(self.ID)
		if err != nil {
			return err
		}
		if err := dataStore.ReplaceLocalPrinters(self, printers); err != nil {
			return err
		}
		state, err := dataStore.State(self)
		if err != nil {
			return err
		}
		for _, printer := range state.Printers {
			if printer.Source != "remote" || printer.SystemName == "" {
				continue
			}
			installed, err := system.IsInstalled(printer.SystemName)
			if err != nil {
				log.Printf("event=remote_printer_reconcile_failed printer_id=%s", printer.ID)
				continue
			}
			if !installed {
				if err := dataStore.SetPrinterSystemName(printer.ID, ""); err != nil {
					return err
				}
				log.Printf("event=remote_printer_removed_externally printer_id=%s", printer.ID)
			}
		}
		log.Printf("event=printer_refresh count=%d", len(printers))
		return nil
	}
	if *demo {
		fatalIf(dataStore.SeedDemo(self))
	}

	token := *devToken
	if token == "" {
		token, err = identity.Token()
		fatalIf(err)
	}

	localListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *localPort))
	fatalIf(err)
	var lanListener net.Listener
	var network *networkdiag.Monitor
	if networkScope == scopeLAN {
		lanListener, err = listenLAN(*lanPort)
		if err != nil {
			network = networkdiag.New(*lanPort, discovery.ServiceType, *localNetworkDeclared)
			network.MarkListenerUnavailable(err)
			log.Printf("event=lan_listener_failed requested_port=%d error=%s mode=client_only", *lanPort, sanitizeLogValue(err.Error()))
		} else {
			network = networkdiag.New(lanListener.Addr().(*net.TCPAddr).Port, discovery.ServiceType, *localNetworkDeclared)
		}
	} else {
		network = networkdiag.NewLoopback(discovery.ServiceType)
	}
	ippProxyListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *ippProxyPort))
	fatalIf(err)
	actualIPPProxyPort := ippProxyListener.Addr().(*net.TCPAddr).Port
	server, err := api.New(dataStore, system, self, refresh, filepath.Join(*dataDir, "spool"), *devToken != "", network, actualIPPProxyPort)
	fatalIf(err)
	localHTTP := newHTTPServer(server.LocalHandler(token))
	go serve(localHTTP, localListener)
	ippProxyHTTP := newHTTPServer(server.LocalIPPHandler())
	go serve(ippProxyHTTP, ippProxyListener)
	var lanHTTP *http.Server
	actualLANPort := 0
	if lanListener != nil {
		lanHTTP = newHTTPServer(server.PublicHandler())
		lanTLSListener := tls.NewListener(lanListener, &tls.Config{
			Certificates: []tls.Certificate{lanCertificate},
			MinVersion:   tls.VersionTLS13,
			NextProtos:   []string{"h2", "http/1.1"},
		})
		go serve(lanHTTP, lanTLSListener)
		actualLANPort = lanListener.Addr().(*net.TCPAddr).Port
		log.Printf("event=lan_listener_bound network=%s transport=tls requested_port=%d actual_address=%s", lanListener.Addr().Network(), *lanPort, lanListener.Addr().String())
	} else if networkScope == scopeLoopback {
		log.Printf("event=lan_listener_disabled reason=loopback_scope")
	} else {
		log.Printf("event=lan_listener_disabled reason=bind_failed mode=client_only")
	}
	log.Printf("event=agent_listening local_port=%d lan_port=%d ipp_proxy_port=%d device_id=%s", localListener.Addr().(*net.TCPAddr).Port, actualLANPort, actualIPPProxyPort, self.ID)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server.RunBackground(ctx)
	if networkScope == scopeLAN {
		go monitorNetwork(ctx, network)
		discoveryService, err := discovery.Start(ctx, self, actualLANPort, func(device model.Device, method string) {
			server.ObserveDiscoveredDevice(device, method)
			log.Printf("event=device_discovered method=%s device_id=%s address=%s", method, device.ID, device.Address)
		}, discovery.Events{
			OnMethodStarted: network.MarkDiscoveryStarted,
			OnMethodError:   network.MarkDiscoveryError,
			OnEntry: func(_ model.Device, isSelf bool) {
				network.MarkEntry(isSelf)
			},
		})
		if err != nil {
			network.MarkDiscoveryUnavailable(err)
		} else {
			server.SetDiscoveryScan(discoveryService.ScanNow)
			defer discoveryService.Close()
		}
	}

	ready := map[string]any{
		"type":            "ready",
		"localUrl":        "http://" + localListener.Addr().String(),
		"lanPort":         actualLANPort,
		"ippProxyPort":    actualIPPProxyPort,
		"token":           token,
		"deviceId":        self.ID,
		"pid":             os.Getpid(),
		"version":         build.Version,
		"commit":          build.Commit,
		"protocolVersion": build.ProtocolVersion,
	}
	encoded, _ := json.Marshal(ready)
	fmt.Println(string(encoded))
	if !*demo {
		startInitialPrinterRefresh(ctx, refresh)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Printf("event=agent_shutdown")
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = localHTTP.Shutdown(shutdownCtx)
	_ = ippProxyHTTP.Shutdown(shutdownCtx)
	if lanHTTP != nil {
		_ = lanHTTP.Shutdown(shutdownCtx)
	}
}

func startInitialPrinterRefresh(ctx context.Context, refresh func() error) {
	go func() {
		log.Printf("event=initial_printer_refresh_started")
		result := make(chan error, 1)
		go func() {
			result <- refresh()
		}()
		select {
		case err := <-result:
			if err != nil {
				log.Printf("event=initial_printer_refresh_failed error=%s", sanitizeLogValue(err.Error()))
				return
			}
			log.Printf("event=initial_printer_refresh_completed")
		case <-ctx.Done():
			log.Printf("event=initial_printer_refresh_cancelled")
		}
	}()
}

func newHTTPServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 * 1024,
	}
}

func validateLoopbackPort(port int) error {
	if port < 0 || port > 65535 {
		return errors.New("IPP proxy port must be between 0 and 65535")
	}
	return nil
}

type networkScope string

const (
	scopeLAN      networkScope = "lan"
	scopeLoopback networkScope = "loopback"
)

func resolveNetworkScope(requested string, demo bool, devToken string) (networkScope, error) {
	switch requested {
	case "", "auto":
		if demo || devToken != "" {
			return scopeLoopback, nil
		}
		return scopeLAN, nil
	case string(scopeLAN):
		return scopeLAN, nil
	case string(scopeLoopback):
		return scopeLoopback, nil
	default:
		return "", fmt.Errorf("invalid network scope %q: expected auto, lan, or loopback", requested)
	}
}

func serve(server *http.Server, listener net.Listener) {
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		log.Printf("HTTP server: %v", err)
	}
}

func listenLAN(preferredPort int) (net.Listener, error) {
	return listenLANWith(net.Listen, preferredPort)
}

func listenLANWith(listen func(string, string) (net.Listener, error), preferredPort int) (net.Listener, error) {
	return listen("tcp", fmt.Sprintf("0.0.0.0:%d", preferredPort))
}

func validateLANPort(port int) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("invalid LAN port %d", port)
	}
	return nil
}

func monitorNetwork(ctx context.Context, monitor *networkdiag.Monitor) {
	monitor.Check(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			monitor.Check(ctx)
		}
	}
}

func fatalIf(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func sanitizeLogValue(value string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(value))
}

func defaultDataDir() string {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "relayprint")
	}
	name := "RelayPrint"
	if runtime.GOOS == "linux" {
		name = "relayprint"
	}
	return filepath.Join(configDir, name)
}
