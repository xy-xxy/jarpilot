package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestBrowserAppCryptoLoginAndFileStreams(t *testing.T) {
	if os.Getenv("JARPILOT_BROWSER_CRYPTO_TEST") != "1" {
		t.Skip("set JARPILOT_BROWSER_CRYPTO_TEST=1 for Chrome integration")
	}
	browser := os.Getenv("JARPILOT_BROWSER_PATH")
	for _, candidate := range []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/usr/bin/google-chrome", "/usr/bin/chromium"} {
		if browser != "" {
			break
		}
		if _, err := os.Stat(candidate); err == nil {
			browser = candidate
			break
		}
	}
	if browser == "" {
		t.Skip("Chrome/Chromium not installed")
	}
	paths := NewPaths(t.TempDir())
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{UIPassword: "browser-admin-password-123", Token: "token"}
	api := NewHandler(NewHub("token", paths.NodesFile()), cfg, paths, nil)
	crypto := &apiServer{paths: paths}
	page := `<!doctype html><html><head><script src="/assets/nacl-fast.min.js"></script><script src="/assets/app-crypto.js"></script></head><body><script>
  (async()=>{
    const fail=message=>{throw Error(message)}, req=window.JarPilotCrypto.request;
    const login=await req('POST','/api/login',{headers:{'Content-Type':'application/json'},body:JSON.stringify({username:'admin',password:'browser-admin-password-123'})});
    if(!login.ok||!(await login.json()).role)fail('encrypted login failed');
    const me=await req('GET','/api/me'), meText=await me.text();
    if(!me.ok||JSON.parse(meText).username!=='admin')fail('encrypted session GET failed: '+me.status+' '+meText);
    const data=new Uint8Array(620000);for(let i=0;i<data.length;i++)data[i]=i%251;
    const form=new FormData();form.append('file',new Blob([data]),'payload.bin');
    const upload=await req('POST','/api/crypto-test-upload',{body:form});
    if(!upload.ok||JSON.parse(await upload.text()).size!==data.length)fail('encrypted multipart upload failed');
    const download=await req('GET','/api/crypto-test-download');
    const received=new Uint8Array(await download.arrayBuffer());
    if(!download.ok||received.length!==data.length||received[0]!==data[0]||received[received.length-1]!==data[data.length-1])fail('encrypted binary download failed');
    document.documentElement.dataset.appCryptoTest='PASS';
  })().catch(error=>{document.documentElement.dataset.appCryptoTest='FAIL';const pre=document.createElement('pre');pre.id='app-crypto-error';pre.textContent=error.stack;document.body.appendChild(pre)});
  </script></body></html>`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/crypto-test":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, page)
		case "/api/crypto-test-upload":
			crypto.serveAppCrypto(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(2 << 20); err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				file, _, err := r.FormFile("file")
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				defer file.Close()
				data, err := io.ReadAll(file)
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				writeJSON(w, 200, map[string]int{"size": len(data)})
			}))
		case "/api/crypto-test-download":
			crypto.serveAppCrypto(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data := make([]byte, 620000)
				for i := range data {
					data[i] = byte(i % 251)
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				_, _ = w.Write(data)
			}))
		default:
			api.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	cmd := exec.Command(browser, "--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--use-mock-keychain", "--password-store=basic", "--disable-dev-shm-usage", "--user-data-dir="+t.TempDir(), "--virtual-time-budget=15000", "--dump-dom", server.URL+"/crypto-test")
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte(`data-app-crypto-test="PASS"`)) {
		message := string(out)
		if index := strings.Index(message, `id="app-crypto-error"`); index >= 0 {
			message = message[index:]
		}
		if len(message) > 1200 {
			message = message[:1200]
		}
		t.Fatalf("browser crypto test failed: %v: %s", err, message)
	}
}
