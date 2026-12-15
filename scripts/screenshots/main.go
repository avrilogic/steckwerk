// Command screenshots takes the pictures in docs/images from the demo, a
// made-up Raspberry Pi (internal/server/demo_test.go). Start the demo, then:
//
//	cd scripts/screenshots && go run . -out ../../docs/images
//
// It drives a local Chrome or Edge without a window; CHROME=<path> picks the
// browser. It has its own go.mod, so steckwerk itself stays free of chromedp.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

var (
	base = flag.String("url", "http://127.0.0.1:7242", "address of the demo")
	out  = flag.String("out", "docs/images", "folder for the PNG files")
)

func main() {
	flag.Parse()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.WindowSize(1100, 760))
	if p := os.Getenv("CHROME"); p != "" {
		opts = append(opts, chromedp.ExecPath(p))
	}
	alloc, stop := chromedp.NewExecAllocator(context.Background(), opts...)
	defer stop()
	ctx, stop := chromedp.NewContext(alloc)
	defer stop()
	// The first run starts the browser; only later runs may have a timeout.
	if err := chromedp.Do(ctx); err != nil {
		log.Fatal(err)
	}
	ctx, stop = context.WithTimeout(ctx, 2*time.Minute)
	defer stop()

	button := func(text string) chromedp.Search {
		return chromedp.Search(fmt.Sprintf(`//button[normalize-space()=%q]`, text))
	}
	locked := chromedp.Search(`//span[contains(., "Schalten gesperrt")]`)
	err := chromedp.Do(ctx,
		chromedp.EmulateViewport(1100, 760, chromedp.EmulateScale(2)),
		scheme("light"),
		printer("standby"),
		chromedp.Navigate(*base+"/login"),
		chromedp.WaitVisible(chromedp.CSS(`input[type=password]`)),
		chromedp.SendKeys(chromedp.CSS(`input[type=password]`), "demo-demo"),
		chromedp.Click(chromedp.CSS(`button.primary`)),
		chromedp.WaitVisible(chromedp.Search(`//h2[normalize-space()="Schalter"]`)),
		shot("overview"),
		chromedp.Click(button("Agent hinzufügen")),
		chromedp.WaitVisible(chromedp.CSS(`textarea`)),
		dialog("add-agent"),
		chromedp.Click(button("Schließen")),
		chromedp.Click(button("Bearbeiten")),
		chromedp.WaitVisible(button("Abbrechen")),
		dialog("switch"),
		chromedp.Click(button("Abbrechen")),
		printer("printing"),
		chromedp.WaitVisible(locked),
		shot("printing"),
		printer("standby"),
		chromedp.WaitNotPresent(locked),
		scheme("dark"),
		shot("overview-dark"),
	)
	if err != nil {
		log.Fatal(err)
	}
}

// scheme sets light or dark, whatever the system of the browser uses.
func scheme(value string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: value}},
		})
		return err
	})
}

// printer sets the state that the demo's made-up Moonraker reports.
func printer(state string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(context.Context, *chromedp.Target) error {
		res, err := http.Get(*base + "/demo/" + state)
		if err != nil {
			return err
		}
		return res.Body.Close()
	})
}

// shot saves the whole page.
func shot(name string) chromedp.Action[chromedp.Void] {
	return save(name, chromedp.FullScreenshot(100))
}

// dialog saves only the window: the shade behind a dialog covers no more.
func dialog(name string) chromedp.Action[chromedp.Void] {
	return save(name, chromedp.CaptureScreenshot())
}

// save waits until the live view has settled and writes the picture.
func save(name string, take chromedp.Action[[]byte]) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		time.Sleep(1500 * time.Millisecond)
		png, err := take(ctx, t)
		if err != nil {
			return err
		}
		path := filepath.Join(*out, name+".png")
		log.Print("wrote ", path)
		return os.WriteFile(path, png, 0o644)
	})
}
