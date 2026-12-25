package web

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"go.uber.org/zap"
)

// The phone client is a progressive web app: it only needs a manifest, a service worker
// and a few icons to be installable from the browser. Everything is generated here so the
// repository carries no binary assets and no build step.

// manifestJSON is served at /manifest.webmanifest.
const manifestJSON = `{
  "name": "tgshelf 手机版",
  "short_name": "tgshelf",
  "description": "浏览、播放、打分，整理已观看的视频",
  "lang": "zh-CN",
  "start_url": "/m",
  "scope": "/",
  "display": "standalone",
  "orientation": "portrait",
  "background_color": "#0f1115",
  "theme_color": "#2563eb",
  "icons": [
    { "src": "/icons/192.png", "sizes": "192x192", "type": "image/png", "purpose": "any" },
    { "src": "/icons/512.png", "sizes": "512x512", "type": "image/png", "purpose": "any" },
    { "src": "/icons/maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable" }
  ]
}`

// serviceWorkerJS caches only the static shell assets. Media and API responses are never
// cached: they are large, they need Range support, and a stale listing would be worse
// than an error page.
const serviceWorkerJS = `const CACHE = 'tgshelf-shell-v1';
const SHELL = ['/manifest.webmanifest', '/icons/192.png', '/icons/512.png', '/icons/maskable-512.png'];

self.addEventListener('install', (event) => {
  event.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  if (event.request.method !== 'GET') return;
  const url = new URL(event.request.url);
  if (url.origin !== self.location.origin) return;
  if (!SHELL.includes(url.pathname)) return; // HTML, media and API always go to the network
  event.respondWith(
    caches.match(event.request).then((hit) => hit || fetch(event.request))
  );
});
`

func (s *Server) handleManifest(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(manifestJSON))
}

func (s *Server) handleServiceWorker(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Service-Worker-Allowed", "/")
	_, _ = w.Write([]byte(serviceWorkerJS))
}

// iconCache keeps the generated icons, so a browser asking for them repeatedly does not
// re-render the same pixels.
var iconCache sync.Map

// handleIcon serves /icons/{name}, where name is "<size>.png" or "maskable-<size>.png".
func (s *Server) handleIcon(w http.ResponseWriter, r *http.Request) {
	size, maskable, ok := parseIconName(r.PathValue("name"))
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	s.serveIcon(w, size, maskable)
}

// handleFavicon answers the browser's automatic request with the same icon, so the
// console stays free of 404 noise.
func (s *Server) handleFavicon(w http.ResponseWriter, _ *http.Request) {
	s.serveIcon(w, 64, false)
}

func (s *Server) serveIcon(w http.ResponseWriter, size int, maskable bool) {
	key := strconv.Itoa(size)
	if maskable {
		key = "maskable-" + key
	}
	var img image.Image
	if cached, hit := iconCache.Load(key); hit {
		img = cached.(image.Image)
	} else {
		img = drawIcon(size, maskable)
		iconCache.Store(key, img)
	}

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if err := png.Encode(w, img); err != nil {
		s.log.Error("web: encoding icon failed", zap.Error(err))
	}
}

// parseIconName accepts "192.png" and "maskable-512.png" and bounds the size, so a crafted
// name cannot make the panel render an enormous image.
func parseIconName(name string) (size int, maskable, ok bool) {
	trimmed := strings.TrimSuffix(name, ".png")
	if trimmed == name {
		return 0, false, false
	}
	if rest, found := strings.CutPrefix(trimmed, "maskable-"); found {
		maskable, trimmed = true, rest
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 16 || n > 1024 {
		return 0, false, false
	}
	return n, maskable, true
}

// drawIcon paints the app icon: a blue tile with a white play triangle. The maskable
// variant fills the whole square so the platform can crop it freely.
func drawIcon(size int, maskable bool) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	bg := color.RGBA{R: 0x25, G: 0x63, B: 0xeb, A: 0xff}
	fg := color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}

	radius := size / 5
	if maskable {
		radius = 0
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if radius > 0 && !insideRoundedSquare(x, y, size, radius) {
				continue
			}
			img.SetRGBA(x, y, bg)
		}
	}

	// The triangle stays inside the central 60% so a maskable crop never cuts it off.
	half := float64(size) * 0.17
	cx, cy := float64(size)/2, float64(size)/2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			dy := math.Abs(fy-cy) / half
			if dy > 1 {
				continue
			}
			left := cx - half*0.6
			right := left + half*1.4*(1-dy)
			if fx >= left && fx <= right {
				img.SetRGBA(x, y, fg)
			}
		}
	}
	return img
}

// insideRoundedSquare reports whether the pixel belongs to a square with rounded corners.
func insideRoundedSquare(x, y, size, r int) bool {
	cx, cy := x, y
	switch {
	case x < r:
		cx = r
	case x >= size-r:
		cx = size - r - 1
	}
	switch {
	case y < r:
		cy = r
	case y >= size-r:
		cy = size - r - 1
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}
