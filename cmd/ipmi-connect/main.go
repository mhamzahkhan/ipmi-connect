// Command ipmi-connect is a browser-based replacement for the Java Web Start
// KVM consoles on legacy Dell (Avocent), Supermicro (ATEN) and AMI MegaRAC (IVTP/IUSB) BMCs.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/mhamzahkhan/ipmi-connect/internal/bmc"
	"github.com/mhamzahkhan/ipmi-connect/internal/web"
)

var version = "dev"

func getVersion() string {
	if version != "dev" && version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

func main() {
	opts := parseArgs(os.Args[1:])
	if opts.ShowVersion {
		fmt.Printf("ipmi-connect %s\n", getVersion())
		os.Exit(0)
	}
	if opts.ShowHelp || opts.Host == "" {
		printUsage()
		os.Exit(0)
	}
	if opts.PortIgnored {
		log.Printf("Ignoring --port: BMC ports are fixed by each vendor's protocol. Use --web-port for the local console.")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first Ctrl+C, restore default handling so a second one exits immediately, even
	// while setup is blocked on the network or the trust question.
	go func() {
		<-ctx.Done()
		log.Printf("[Signal] Caught shutdown signal, cleaning up BMC session (Ctrl+C again to force quit)...")
		stop()
	}()

	// Settle HTTPS trust before asking for credentials, unless AMI was opted into HTTP.
	policy, err := newTrustPolicy(openTrustStore(), opts.Host, opts)
	if err != nil {
		log.Fatalf("%v", err)
	}
	targetType, err := selectTrustedVendor(ctx, opts, policy, askOnTerminal(ctx), portOpen)
	if err != nil {
		if ctx.Err() != nil {
			return // interrupted at the question; nothing to clean up yet
		}
		log.Fatalf("[Trust] %v", err)
	}
	tlsPolicy := tlsPolicyFor(policy, opts.Host)

	user, password, err := resolveCredentials(opts, os.Getenv, bmc.ReadPassword)
	if err != nil {
		log.Fatalf("Error reading password: %v", err)
	}

	server := web.NewServer(opts.WebPort, bmc.SessionState{
		Host:         opts.Host,
		TargetType:   targetType,
		Connected:    true,
		PowerState:   bmc.PowerStateUnknown,
		ScreenWidth:  1024,
		ScreenHeight: 768,
	})

	webPort := "443"
	if targetType == bmc.TargetAMI && opts.AllowInsecureChannels {
		webPort = "80"
	}
	go reportPing(ctx, webAddress(opts.Host, webPort), server.SetPing)

	var logout func()
	switch targetType {
	case bmc.TargetDell:
		logout = runDell(ctx, server, opts.Host, user, password, tlsPolicy, opts.AllowInsecureChannels)
	case bmc.TargetSupermicro:
		logout = runSupermicro(ctx, server, opts.Host, user, password, tlsPolicy)
	case bmc.TargetAMI:
		logout, err = runAMI(ctx, server, opts, user, password, tlsPolicy)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Fatalf("[AMI] %v", err)
		}
	default:
		log.Fatalf("Unknown or unsupported target type: %s", targetType)
	}
	// The Dell allows a single GUI session: whatever happens from here, log out on the way out.
	defer logout()

	if ctx.Err() != nil {
		return // interrupted during setup; the deferred logout runs
	}

	if err := server.Run(ctx, !opts.NoBrowser); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("Server error: %v", err)
	}
}
