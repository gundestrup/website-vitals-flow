// uitest drives the real dashboard in headless Chrome and clicks
// through the interactive flows smoke cannot see: add/edit/delete of
// sites — above all with slash-containing keys, where a raw (unencoded)
// key in a fetch URL silently 405s without any console error. Exits
// non-zero on the first failed step or when console errors appear.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/gundestrup/website-vitals-flow/internal/chrome"
)

var base string

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: uitest <base-url>")
		os.Exit(2)
	}
	base = strings.TrimSuffix(os.Args[1], "/")

	path, _, err := chrome.Find(os.Getenv("WVF_BROWSER_PATH"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bctx, cancel, err := chrome.Launch(context.Background(), path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer cancel()
	tabCtx, _ := chromedp.NewContext(bctx)

	u := &ui{tab: tabCtx}
	if err := u.install(); err != nil {
		fail("install dialog stubs: %v", err)
	}

	// seed through the API: one slash-key + one plain site
	seedSite("http://ui-slash.test:9100/a/b") // key ui-slash.test:9100/a/b
	seedSite("http://ui-plain.test:9101")     // key ui-plain.test:9101

	step("front page renders rows", u.testFrontRenders)
	step("add slash-key site via toolbar", u.testAddSite)
	step("delete slash-key site from detail page", u.testDeleteFromDetail)
	step("delete slash-key site from front row", u.testDeleteFromFrontRow)
	step("edit schedule via detail page", u.testEditSchedule)
	step("scan button enqueues job", u.testScanEnqueuesJob)
	step("no console errors", u.testConsoleClean)

	fmt.Println("uitest ok: all interaction flows pass")
}

// ui wraps the tab with eval helpers — every interaction goes through
// real DOM clicks/input events so Alpine's handlers fire exactly as in
// a browser.
type ui struct {
	tab context.Context
}

func fail(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "uitest FAIL: "+f+"\n", a...)
	os.Exit(1)
}

func step(name string, fn func() error) {
	if err := fn(); err != nil {
		fail("%s: %v", name, err)
	}
	fmt.Printf("  ok: %s\n", name)
}

// install stubs the blocking dialogs (confirm/prompt/alert would freeze
// headless) and collects console errors — injected into every document
// so the stubs survive navigations.
func (u *ui) install() error {
	return chromedp.Do(u.tab, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, page.AddScriptToEvaluateOnNewDocument,
			page.AddScriptToEvaluateOnNewDocumentParams{Source: `
window.__e=[];
window.addEventListener('error',e=>__e.push(e.message));
(function(){const o=console.error;console.error=(...a)=>{__e.push(a.join(' '));return o.apply(console,a)}})();
window.confirm=()=>true;
window.alert=()=>{};
window.__promptQueue=[];
window.prompt=(m,d)=>window.__promptQueue.length?window.__promptQueue.shift():(d||'');
`})
		return err
	}))
}

// eval runs expr and returns the JSON-marshalled result value.
func (u *ui) eval(expr string) (string, error) {
	rbv := true
	var out string
	err := chromedp.Do(u.tab, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		r, err := cdp.Call(ctx, t, runtime.Evaluate,
			runtime.EvaluateParams{Expression: expr, ReturnByValue: &rbv})
		if err == nil && r.Result != nil {
			out = fmt.Sprintf("%v", r.Result.Value)
			// string results arrive JSON-quoted — strip for clean compares
			if unq, uerr := strconv.Unquote(out); uerr == nil {
				out = unq
			}
		}
		return err
	}))
	return out, err
}

// waitFor polls expr until it evaluates to the JS boolean true.
func (u *ui) waitFor(desc, expr string) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		out, err := u.eval(expr)
		if err == nil && out == "true" {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s", desc)
}

func (u *ui) navigate(path string) error {
	return chromedp.Do(u.tab, chromedp.Navigate(base+path), chromedp.Sleep(400*time.Millisecond))
}

// --- API helpers: assertions run against the server's real state ---

func api(method, path, body string) (int, string) {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, base+path, rdr)
	if err != nil {
		fail("api request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fail("api %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func seedSite(url string) {
	code, body := api("POST", "/api/sites", fmt.Sprintf(`{"url":%q}`, url))
	if code != 200 {
		fail("seed %s: %d %s", url, code, body)
	}
}

func siteKeys() []string {
	_, body := api("GET", "/api/sites", "")
	var sites []struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(body), &sites); err != nil {
		fail("parse sites: %v", err)
	}
	var keys []string
	for _, s := range sites {
		keys = append(keys, s.Key)
	}
	return keys
}

func hasKey(key string) bool {
	for _, k := range siteKeys() {
		if k == key {
			return true
		}
	}
	return false
}

func waitKey(key string, want bool) error {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if hasKey(key) == want {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("key %q present=%v, want %v", key, !want, want)
}

// jsq JSON-quotes a string for embedding in a JS expression.
func jsq(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	_ = enc.Encode(s) // Encode appends \n — trimmed below
	return strings.TrimSpace(b.String())
}

// --- the flows ---

func (u *ui) testFrontRenders() error {
	if err := u.navigate("/"); err != nil {
		return err
	}
	// x-for rows appear only after load() fetches — proves Alpine
	// hydrated and the API round-trip works
	return u.waitFor("seeded rows", `[...document.querySelectorAll('tbody tr')].some(r=>r.textContent.includes('ui-plain.test:9101'))`)
}

func (u *ui) testAddSite() error {
	// type into the url field (x-model listens to input events), click add
	if _, err := u.eval(`(()=>{const i=document.querySelector('input.fld-url');
		i.value='http://ui-add.test:9102/x/y';
		i.dispatchEvent(new Event('input'));return true})()`); err != nil {
		return err
	}
	if _, err := u.eval(`(()=>{const b=[...document.querySelectorAll('button')]
		.find(x=>x.textContent.trim()==='add site');if(!b)return 'no add button';b.click();return 'clicked'})()`); err != nil {
		return err
	}
	// slash key created through the real UI path — the POST body carries
	// the key so this passed even before the fix; the value is in the
	// next two tests
	return waitKey("ui-add.test:9102/x/y", true)
}

func (u *ui) testDeleteFromDetail() error {
	key := "ui-add.test:9102/x/y"
	if err := u.navigate("/site/ui-add.test%3A9102%2Fx%2Fy"); err != nil {
		return err
	}
	if err := u.waitFor("detail eyebrow",
		`[...document.querySelectorAll('.eyebrow')].some(e=>e.textContent.trim()===`+jsq(key)+`)`); err != nil {
		return err
	}
	out, err := u.eval(`(()=>{const b=[...document.querySelectorAll('button')]
		.find(x=>x.textContent.trim()==='✕');if(!b)return 'no delete button';b.click();return 'clicked'})()`)
	if err != nil {
		return err
	}
	if out != "clicked" {
		return fmt.Errorf("delete button: %s", out)
	}
	// success = navigate home AND the server actually dropped the site
	if err := u.waitFor("navigate home", `location.pathname==='/'`); err != nil {
		return err
	}
	return waitKey(key, false)
}

func (u *ui) testDeleteFromFrontRow() error {
	key := "ui-slash.test:9100/a/b"
	if err := u.navigate("/"); err != nil {
		return err
	}
	if err := u.waitFor("slash row", `[...document.querySelectorAll('tbody tr')].some(r=>r.textContent.includes(`+jsq(key)+`))`); err != nil {
		return err
	}
	out, err := u.eval(`(()=>{const row=[...document.querySelectorAll('tbody tr')]
		.find(r=>r.textContent.includes(` + jsq(key) + `));
		if(!row)return 'no row';const b=row.querySelector('button.is-light');
		if(!b)return 'no delete button';b.click();return 'clicked'})()`)
	if err != nil {
		return err
	}
	if out != "clicked" {
		return fmt.Errorf("row delete: %s", out)
	}
	return waitKey(key, false)
}

func (u *ui) testEditSchedule() error {
	if err := u.navigate("/site/ui-plain.test%3A9101"); err != nil {
		return err
	}
	if err := u.waitFor("detail eyebrow",
		`[...document.querySelectorAll('.eyebrow')].some(e=>e.textContent.trim()==='ui-plain.test:9101')`); err != nil {
		return err
	}
	// prompt queue: schedule '2h', only '' — then confirm(deep)=true
	if _, err := u.eval(`window.__promptQueue=['2h',''];'queued'`); err != nil {
		return err
	}
	out, err := u.eval(`(()=>{const b=[...document.querySelectorAll('button')]
		.find(x=>x.textContent.trim()==='edit');if(!b)return 'no edit button';b.click();return 'clicked'})()`)
	if err != nil {
		return err
	}
	if out != "clicked" {
		return fmt.Errorf("edit button: %s", out)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		_, body := api("GET", "/api/sites", "")
		var sites []struct {
			Key      string `json:"key"`
			Schedule string `json:"schedule"`
		}
		_ = json.Unmarshal([]byte(body), &sites)
		for _, s := range sites {
			if s.Key == "ui-plain.test:9101" && s.Schedule == "2h" {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("schedule never became 2h")
}

func (u *ui) testScanEnqueuesJob() error {
	if err := u.navigate("/site/ui-plain.test%3A9101"); err != nil {
		return err
	}
	if err := u.waitFor("detail eyebrow",
		`[...document.querySelectorAll('.eyebrow')].some(e=>e.textContent.trim()==='ui-plain.test:9101')`); err != nil {
		return err
	}
	out, err := u.eval(`(()=>{const b=[...document.querySelectorAll('button.is-primary')]
		.find(x=>x.textContent.trim()==='scan');if(!b)return 'no scan button';b.click();return 'clicked'})()`)
	if err != nil {
		return err
	}
	if out != "clicked" {
		return fmt.Errorf("scan button: %s", out)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		_, body := api("GET", "/api/jobs", "")
		var jobs []map[string]any
		_ = json.Unmarshal([]byte(body), &jobs)
		if len(jobs) > 0 {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("no job appeared")
}

func (u *ui) testConsoleClean() error {
	out, err := u.eval(`JSON.stringify(window.__e||[])`)
	if err != nil {
		return err
	}
	for _, kw := range []string{"Alpine", "Uncaught", "is not defined",
		"Cannot read propert", "TypeError", "ReferenceError"} {
		if strings.Contains(out, kw) {
			return fmt.Errorf("console errors: %s", out[:min(len(out), 1500)])
		}
	}
	return nil
}
