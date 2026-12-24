// Command atrium-tray runs the Atrium LMS server with a system tray icon.
package main

import (
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"fyne.io/systray"

	"github.com/jwaechter/atrium/internal/platform/version"
)

//go:embed assets/atrium.png
var pngIcon []byte

//go:embed assets/atrium.ico
var icoIcon []byte

func main() {
	fs := flag.NewFlagSet("atrium-tray", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	showVersion := fs.Bool("version", false, "print version and exit")
	noBrowser := fs.Bool("no-browser", false, "do not open the web interface on startup")
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if *showVersion {
		fmt.Print(version.Info())
		return
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "atrium-tray takes no positional arguments")
		os.Exit(2)
	}

	openOnStart := !*noBrowser && os.Getenv("ATRIUM_TRAY_NO_BROWSER") != "1"
	desktop := newDesktop(openOnStart)
	defer desktop.stop()
	go handleSignals(desktop)
	systray.Run(desktop.onReady, desktop.onExit)
}

func handleSignals(d *desktop) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	select {
	case <-signals:
		systray.Quit()
	case <-d.done:
	}
}

func (d *desktop) onReady() {
	icon := pngIcon
	if runtime.GOOS == "windows" {
		icon = icoIcon
	}
	systray.SetIcon(icon)
	systray.SetTitle("Atrium")
	if d.startErr != nil {
		systray.SetTooltip("Atrium LMS failed to start: " + d.startErr.Error())
		errorItem := systray.AddMenuItem("Atrium failed to start", d.startErr.Error())
		errorItem.Disable()
	} else {
		systray.SetTooltip("Atrium LMS — " + d.url)
		openItem := systray.AddMenuItem("Open Atrium", d.url)
		urlItem := systray.AddMenuItem(d.url, "Atrium LMS URL")
		urlItem.Disable()
		d.bindOpenTarget(openItem, d.url)
		systray.SetOnTapped(func() { d.openTarget(d.url) })
		if d.openBrowserOnStart {
			go d.openTarget(d.url)
		}
	}
	if d.dataDir != "" {
		dataItem := systray.AddMenuItem("Open data folder", d.dataDir)
		d.bindOpenTarget(dataItem, d.dataDir)
	}
	if d.logPath != "" {
		logItem := systray.AddMenuItem("Open log file", d.logPath)
		d.bindOpenTarget(logItem, d.logPath)
	}
	systray.AddSeparator()
	quitItem := systray.AddMenuItem("Quit Atrium", "Stop the server and exit")
	go func() {
		for {
			select {
			case <-quitItem.ClickedCh:
				systray.Quit()
				return
			case <-d.done:
				return
			}
		}
	}()
	if d.startErr != nil && d.logPath != "" {
		systray.SetOnTapped(func() { d.openTarget(d.logPath) })
	}
}

func (d *desktop) bindOpenTarget(item *systray.MenuItem, target string) {
	if item == nil {
		return
	}
	go func() {
		for {
			select {
			case <-item.ClickedCh:
				d.openTarget(target)
			case <-d.done:
				return
			}
		}
	}()
}

func (d *desktop) onExit() {
	d.stop()
}
