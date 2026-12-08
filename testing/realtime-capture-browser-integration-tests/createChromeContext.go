package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

func createChromeContext(chromeWsUrl string) (context.Context, context.CancelFunc) {
	var allocCtx context.Context
	var allocCtxCancel context.CancelFunc

	if chromeWsUrl == "EXEC" || chromeWsUrl == "DESKTOP" {
		allocCtx, allocCtxCancel = createDesktopChromeAllocator(chromeWsUrl != "DESKTOP")
	} else {
		allocCtx, allocCtxCancel = createRemoteChromeAllocator(chromeWsUrl)
	}

	logFile, err := os.Create("chrome.log")
	if err != nil {
		log.Fatal(err)
	}

	var removeBase64Data = regexp.MustCompile(`"data":"/9j/.*?"`)
	logPrint := func(format string, v ...any) {
		logRecord := fmt.Sprintf(format, v...)
		logRecord = removeBase64Data.ReplaceAllString(logRecord, `"data":"<base64 data>"`)
		_, _ = fmt.Fprintln(logFile, logRecord)
	}

	taskCtx, cancel := chromedp.NewContext(
		allocCtx, chromedp.WithLogf(logPrint), chromedp.WithDebugf(cdpSummaryLogger(logPrint)),
	)

	return taskCtx, func() {
		cancel()
		allocCtxCancel()

		_ = logFile.Close()
	}
}

func createRemoteChromeAllocator(chromeWsUrl string) (context.Context, context.CancelFunc) {
	devtoolsWsURL := flag.String("devtools-ws-url", chromeWsUrl, "DevTools WebSocket URL")
	flag.Parse()

	return remote.NewAllocator(context.Background(), *devtoolsWsURL)
}

func createDesktopChromeAllocator(headless bool) (context.Context, context.CancelFunc) {
	opts := chromedp.DefaultExecAllocatorOptions[:]
	if !headless {
		opts = append(opts, chromedp.VisibleWindow)
	}

	return chromedp.NewExecAllocator(context.Background(), opts...)
}

// cdpMessageFields are the fields of a DevTools protocol message that say what happened, without
// what it carried.
var cdpMessageFields = regexp.MustCompile(`"(id|method)":("[^"]*"|\d+)`)

// cdpSummaryLogger makes the debug logger of chromedp: of each DevTools protocol message it logs only
// the direction, id and method, and whether it is an error. chrome.log is uploaded as an artifact of
// the public repository, and the whole messages carry the login and password typed into Dekanat
// (one Input.dispatchKeyEvent per character), its cookies and session ids, and the pages it returns.
func cdpSummaryLogger(logPrint func(format string, v ...any)) func(format string, v ...any) {
	return func(format string, v ...any) {
		if (format != "<- %s" && format != "-> %s") || len(v) != 1 {
			logPrint(format, v...)
			return
		}

		message := fmt.Sprintf("%s", v[0])
		fields := cdpMessageFields.FindAllString(message, -1)
		if strings.Contains(message, `"error":{`) {
			fields = append(fields, "error")
		}
		logPrint("%s %s", format[:2], strings.Join(fields, " "))
	}
}
