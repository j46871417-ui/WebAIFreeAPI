package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"webaifree.local/v2/internal/api"
	"webaifree.local/v2/internal/buildinfo"
	"webaifree.local/v2/internal/desktop"
	"webaifree.local/v2/internal/portable"
	"webaifree.local/v2/internal/security"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	showVersion := flag.Bool("version", false, "print product version and exit")
	doctor := flag.Bool("doctor", false, "print diagnostic JSON snapshot and exit")
	preview := flag.Bool("preview", false, "open desktop window in safe preview mode")
	recoverFlag := flag.Bool("recover", false, "open standalone recovery")
	serve := flag.Bool("serve", false, "run headless core API and control server")
	controlStdin := flag.Bool("control-stdin", false, "read control token from stdin line and emit handshake JSON")
	stateDirFlag := flag.String("state-dir", "", "override state directory")
	page := flag.String("page", "providers", "initial desktop page")
	apiPort := flag.Int("api-port", 0, "override API port for headless mode")
	flag.Parse()

	if *showVersion {
		fmt.Printf("%s %s\n", buildinfo.ProductName, buildinfo.Version)
		return nil
	}

	stateDir := *stateDirFlag
	if stateDir == "" {
		stateDir = portable.DefaultStateDir()
	}

	exeName := strings.ToLower(filepath.Base(os.Args[0]))
	if *recoverFlag || strings.HasPrefix(exeName, "webaifreeapirecovery") {
		if *serve {
			rep := portable.StandaloneRecovery(stateDir, portable.RecoveryOptions{CleanLocks: true})
			data, _ := json.MarshalIndent(rep, "", "  ")
			fmt.Println(string(data))
			if !rep.Success() {
				return errors.New("recovery finished with errors")
			}
			return nil
		}
		return desktop.RunRecovery(stateDir)
	}

	if *doctor {
		ctrl, err := api.NewController(stateDir, nil)
		if err != nil {
			return err
		}
		defer ctrl.Close()
		fmt.Println(ctrl.FormatDoctorJSON())
		return nil
	}

	if *serve {
		return runServe(stateDir, *controlStdin, *apiPort)
	}

	var inst *portable.Instance
	if !*preview {
		var err error
		inst, err = portable.AcquireInstance(stateDir)
		if err != nil {
			return err
		}
		defer inst.Close()
	}

	ctrl, err := api.NewController(stateDir, nil)
	if err != nil {
		if !*preview {
			return desktop.RunRecovery(stateDir)
		}
		return err
	}
	defer ctrl.WaitAndClose(5 * time.Second)

	if !*preview && ctrl.Snapshot().Settings.APIEnabled {
		if err := ctrl.StartAPI(); err != nil {
			ctrl.Events().Warnf("api", "Автозапуск API отложен: %v", err)
		}
	}

	return desktop.Run(ctrl, *page, *preview)
}

func runServe(stateDir string, controlStdin bool, portOverride int) error {
	inst, err := portable.AcquireInstance(stateDir)
	if err != nil {
		return err
	}
	defer inst.Close()

	ctrl, err := api.NewController(stateDir, nil)
	if err != nil {
		return err
	}
	defer ctrl.WaitAndClose(5 * time.Second)

	if portOverride >= 1024 && portOverride <= 65535 {
		snap := ctrl.Snapshot()
		if snap.LoadError == "" {
			next := snap.Settings
			next.APIPort = portOverride
			_ = ctrl.UpdateSettings(next)
		}
	}

	if ctrl.Snapshot().Settings.APIEnabled {
		if err := ctrl.StartAPI(); err != nil {
			ctrl.Events().Warnf("api", "API startup skipped: %v", err)
		}
	}

	shutdownCh := make(chan struct{})
	var cs *api.ControlServer
	if controlStdin {
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil && len(strings.TrimSpace(line)) == 0 {
			return errors.New("expected control token on stdin")
		}
		token := strings.TrimSpace(line)
		if len(token) < 32 {
			return errors.New("control token too short")
		}
		cs, err = api.StartControlServer("127.0.0.1:0", token, ctrl, func() {
			select {
			case <-shutdownCh:
			default:
				close(shutdownCh)
			}
		})
		if err != nil {
			return err
		}
		defer cs.Close()

		snap := ctrl.Snapshot()
		handshake, _ := json.Marshal(map[string]any{
			"control_url": "http://" + cs.Addr(),
			"api_url":     snap.APIURL,
			"api_running": snap.APIRunning,
			"pid":         os.Getpid(),
		})
		fmt.Println(string(handshake))

		// Exit cleanly when parent GUI closes stdin pipe.
		go func() {
			for {
				if _, err := reader.ReadByte(); err != nil {
					select {
					case <-shutdownCh:
					default:
						close(shutdownCh)
					}
					return
				}
			}
		}()
	} else {
		token, err := security.GenerateControlToken()
		if err != nil {
			return err
		}
		cs, err = api.StartControlServer("127.0.0.1:0", token, ctrl, func() {
			select {
			case <-shutdownCh:
			default:
				close(shutdownCh)
			}
		})
		if err != nil {
			return err
		}
		defer cs.Close()
		fmt.Fprintf(os.Stderr, "WebAIFreeAPI v2 serving API at %s\n", ctrl.Snapshot().APIURL)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-sigCh:
	case <-shutdownCh:
	}
	return nil
}
