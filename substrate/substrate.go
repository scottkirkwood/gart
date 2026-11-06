// Stolen from Substrate Watercolor, J Tarbell, June 2004
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	_ "image/png"
	"math"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/scottkirkwood/gart"
)

const (
	// Canvas and image dimensions
	dimx = 1024 // Width in pixels
	dimy = 768  // Height in pixels
	dpmm = 3.2  // Dots per mm for PNG rasterizer

	width            = float64(dimx) / dpmm
	height           = float64(dimy) / dpmm
	defaultLineWidth = 0.3
	bgColor          = 245 // Paper gray background tone (255 for pure white)

	// Simulation limits
	maxnum         = 256     // Maximum number of concurrent cracks
	maxPal         = 512     // Maximum palette colors
	startingCracks = 10      // Initial cracks created at startup
	initialSeeds   = 16      // Random seed points placed on the grid
	defaultIters   = 1200    // Default drawing iterations (balanced whitespace)
	findTimeout    = 1000000 // Max iterations when searching for a crack seed

	// Grid state markers
	emptyAngle     = 10001 // Value representing an empty cell in cgrid
	crackThreshold = 10000 // Cell values < crackThreshold represent active crack angles

	// Crack propagation steps (in pixels)
	crackStartStep = 0.61 // Step distance when launching a new crack
	crackMoveStep  = 0.42 // Step distance per iteration
	openSpaceStep  = 0.81 // Step distance when raycasting for region boundary
	boundJitter    = 0.33 // Random positional jitter
	crackAlpha     = 85   // Alpha transparency of black crack points (0-255)

	// SandPainter watercolor parameters
	grains        = 64    // Number of sand grains deposited per step
	grainMin      = 0.01  // Initial minimum grain scale
	grainMax      = 0.1   // Initial maximum grain scale
	grainModDelta = 0.050 // Grain modulation variation range [-delta, delta]
)

type degrees int

// LineSegment represents a continuous straight-line vector stroke of a crack
type LineSegment struct {
	X1, Y1 float64
	X2, Y2 float64
}

// AxiDrawConfig defines physical paper dimensions and margins for AxiDraw V3
type AxiDrawConfig struct {
	PaperWidth  float64 // mm, e.g. 279.4 for US Letter Landscape
	PaperHeight float64 // mm, e.g. 215.9 for US Letter Landscape
	Margin      float64 // mm, e.g. 15.0 margin around plotting area
	PenWidth    float64 // mm, e.g. 0.3 for a 0.3mm pen tip
}

func defaultAxiDrawConfig(paper string, penWidth float64) AxiDrawConfig {
	cfg := AxiDrawConfig{
		PaperWidth:  279.4,
		PaperHeight: 215.9,
		Margin:      15.0,
		PenWidth:    0.3,
	}
	if strings.ToLower(paper) == "a4" {
		cfg.PaperWidth = 297.0
		cfg.PaperHeight = 210.0
	}
	if penWidth > 0 {
		cfg.PenWidth = penWidth
	}
	return cfg
}

var (
	seedFlag       = flag.String("seed", "", "Hex value for the seed to use (leave empty for random)")
	paletteFlag    = flag.String("palette", "pollockShimmering.jpg", "Path to color palette image")
	iterationsFlag = flag.Int("iterations", defaultIters, "Number of drawing iterations")
	portFlag       = flag.Int("port", 8080, "HTTP server port for UI mode")
	uiFlag         = flag.Bool("ui", true, "Launch interactive UI viewer in browser")
	svgFlag        = flag.Bool("svg", false, "Also export AxiDraw vector SVG in headless mode")
	paperFlag      = flag.String("paper", "letter", "Paper size for AxiDraw SVG (letter, a4)")
	penFlag        = flag.Float64("pen", 0.3, "Pen tip width in mm for SVG stroke width")
)

func main() {
	flag.Parse()

	if !*uiFlag {
		// Headless batch mode
		ctx, g, sub, err := generateSubstrate(*seedFlag, *paletteFlag, *iterationsFlag)
		if err != nil {
			fmt.Printf("Generation error: %v\n", err)
			return
		}
		if err := g.SafeWrite(ctx, "samples/substrate-", ".png"); err != nil {
			fmt.Printf("Unable to write PNG: %v\n", err)
			return
		}
		if *svgFlag {
			svgCfg := defaultAxiDrawConfig(*paperFlag, *penFlag)
			svgCtx := sub.generateAxiDrawSVG(svgCfg)
			if err := g.SafeWrite(svgCtx, "samples/substrate-", ".svg"); err != nil {
				fmt.Printf("Unable to write AxiDraw SVG: %v\n", err)
				return
			}
			fmt.Printf("Exported AxiDraw SVG (%d vector paths)\n", len(sub.segments))
		}
		return
	}

	// Interactive UI mode
	server := newSubstrateServer(*seedFlag, *paletteFlag, *iterationsFlag)
	addr := fmt.Sprintf(":%d", *portFlag)
	url := fmt.Sprintf("http://localhost:%d", *portFlag)

	fmt.Printf("\n🎨 Substrate Watercolor Studio & AxiDraw V3 Exporter\n")
	fmt.Printf("Serving at %s\n", url)
	fmt.Printf("Palette: %s | Default iterations: %d\n", *paletteFlag, *iterationsFlag)
	fmt.Printf("Press Ctrl+C to exit.\n\n")

	// Open browser automatically in background
	go openBrowser(url)

	if err := http.ListenAndServe(addr, server.routes()); err != nil {
		fmt.Printf("Server failed: %v\n", err)
	}
}

// generateSubstrate runs the simulation and renders both the raster image and canvas context
func generateSubstrate(hexSeed, palettePath string, iters int) (*gart.Context, gart.Seed, *Substrate, error) {
	g, err := gart.Init(hexSeed)
	if err != nil {
		return nil, g, nil, fmt.Errorf("unable to init seed: %w", err)
	}

	palette, err := takeColors(palettePath)
	if err != nil {
		return nil, g, nil, fmt.Errorf("unable to get palette from %q: %w", palettePath, err)
	}

	ctx := gart.NewContext(width, height)
	ctx.SetFillColor(color.Gray{bgColor})
	ctx.FillRect(0, 0, width, height)
	ctx.SetStrokeColor(color.Black)
	ctx.SetStrokeWidth(defaultLineWidth)

	s := newSubstrate(ctx, dimx, dimy, maxnum, palette)
	s.begin()

	numIters := iters
	if numIters <= 0 {
		numIters = defaultIters
	}
	s.draw(numIters)

	ctx.DrawImage(0, 0, s.img, dpmm)
	return ctx, g, &s, nil
}

type Substrate struct {
	ctx   *gart.Context
	cgrid []degrees
	img   *image.RGBA

	cracks             []*Crack
	segments           []LineSegment
	goodcolor          color.Palette
	dimx, dimy, maxnum int
}

func newSubstrate(ctx *gart.Context, dimx, dimy, maxnum int, palette color.Palette) Substrate {
	img := image.NewRGBA(image.Rect(0, 0, dimx, dimy))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = bgColor
		img.Pix[i+1] = bgColor
		img.Pix[i+2] = bgColor
		img.Pix[i+3] = 255
	}
	return Substrate{
		ctx:       ctx,
		cgrid:     make([]degrees, dimy*dimx),
		img:       img,
		cracks:    make([]*Crack, 0, maxnum),
		segments:  make([]LineSegment, 0, 512),
		goodcolor: palette,
		dimx:      dimx,
		dimy:      dimy,
		maxnum:    maxnum,
	}
}

func (s *Substrate) begin() {
	for y := 0; y < s.dimy; y++ {
		for x := 0; x < s.dimx; x++ {
			s.setAngle(x, y, emptyAngle)
		}
	}
	for k := 0; k < initialSeeds; k++ {
		x := rand.Intn(s.dimx)
		y := rand.Intn(s.dimy)
		s.setAngle(x, y, degrees(rand.Intn(360)))
	}

	for k := 0; k < startingCracks; k++ {
		s.makeCrack()
	}
}

func (s *Substrate) setAngle(x, y int, deg degrees) {
	s.cgrid[y*s.dimx+x] = deg
}

func (s *Substrate) getAngle(x, y int) degrees {
	return s.cgrid[y*s.dimx+x]
}

func (s *Substrate) inBounds(x, y int) bool {
	return x >= 0 && x < s.dimx && y >= 0 && y < s.dimy
}

func (s *Substrate) draw(iters int) {
	for i := 0; i < iters; i++ {
		for n := 0; n < len(s.cracks); n++ {
			s.cracks[n].move(s)
		}
	}
	// Flush any cracks still propagating at end of simulation
	for _, c := range s.cracks {
		s.recordSegment(c.startX, c.startY, c.x, c.y)
	}
}

func (s *Substrate) makeCrack() {
	if len(s.cracks) < s.maxnum {
		s.cracks = append(s.cracks, newCrack(s))
	}
}

func (s *Substrate) recordSegment(x1, y1, x2, y2 float64) {
	dx := x2 - x1
	dy := y2 - y1
	if dx*dx+dy*dy > 1.0 { // ignore zero/trivial length
		s.segments = append(s.segments, LineSegment{X1: x1, Y1: y1, X2: x2, Y2: y2})
	}
}

// generateAxiDrawSVG creates a vector canvas scaled and centered for AxiDraw V3 pen plotting
func (s *Substrate) generateAxiDrawSVG(cfg AxiDrawConfig) *gart.Context {
	availW := cfg.PaperWidth - 2*cfg.Margin
	availH := cfg.PaperHeight - 2*cfg.Margin

	scale := math.Min(availW/float64(s.dimx), availH/float64(s.dimy))
	offsetX := (cfg.PaperWidth - float64(s.dimx)*scale) / 2.0
	offsetY := (cfg.PaperHeight - float64(s.dimy)*scale) / 2.0

	ctx := gart.NewContext(cfg.PaperWidth, cfg.PaperHeight)
	ctx.SetStrokeColor(color.Black)
	ctx.SetStrokeWidth(cfg.PenWidth)

	for _, seg := range s.segments {
		px1 := offsetX + seg.X1*scale
		py1 := cfg.PaperHeight - (offsetY + seg.Y1*scale)
		px2 := offsetX + seg.X2*scale
		py2 := cfg.PaperHeight - (offsetY + seg.Y2*scale)

		ctx.MoveTo(px1, py1)
		ctx.LineTo(px2, py2)
	}
	ctx.Stroke()
	return ctx
}

func (s *Substrate) drawPointAlpha(x, y int, c color.NRGBA) {
	if !s.inBounds(x, y) {
		return
	}
	offset := s.img.PixOffset(x, y)
	dstR := s.img.Pix[offset]
	dstG := s.img.Pix[offset+1]
	dstB := s.img.Pix[offset+2]

	a := uint32(c.A)
	invA := 255 - a

	s.img.Pix[offset] = uint8((uint32(c.R)*a + uint32(dstR)*invA) / 255)
	s.img.Pix[offset+1] = uint8((uint32(c.G)*a + uint32(dstG)*invA) / 255)
	s.img.Pix[offset+2] = uint8((uint32(c.B)*a + uint32(dstB)*invA) / 255)
	s.img.Pix[offset+3] = 255
}

type Crack struct {
	x, y           float64
	startX, startY float64
	t              degrees
	color          color.Color
	grain          float64
}

func newCrack(s *Substrate) *Crack {
	c := &Crack{
		color: s.goodcolor[rand.Intn(len(s.goodcolor))],
		grain: randRange(grainMin, grainMax),
	}
	c.findStart(s)
	return c
}

func (c *Crack) regionColor(s *Substrate) {
	rx := c.x
	ry := c.y

	for {
		dx, dy := calcDxy(c.t, openSpaceStep)
		rx += dy
		ry -= dx
		cx, cy := int(rx), int(ry)
		if !s.inBounds(cx, cy) {
			break
		}
		if s.getAngle(cx, cy) > crackThreshold {
			// Space is open
		} else {
			break
		}
	}
	c.render(s, rx, ry, c.x, c.y)
}

func (c *Crack) findStart(s *Substrate) {
	if px, py, found := s.findRandomPoint(); found {
		ang := s.getAngle(px, py)
		randDeg := degrees(90 + randRange(-2, 2.1))
		if rand.Intn(100) < 50 {
			ang -= randDeg
		} else {
			ang += randDeg
		}
		c.startCrack(float64(px), float64(py), ang)
	}
}

func (s *Substrate) findRandomPoint() (x, y int, found bool) {
	for timeout := 0; timeout < findTimeout; timeout++ {
		px := rand.Intn(s.dimx)
		py := rand.Intn(s.dimy)
		if s.getAngle(px, py) < crackThreshold {
			return px, py, true
		}
	}
	return 0, 0, false
}

func (c *Crack) startCrack(X, Y float64, T degrees) {
	c.x = X
	c.y = Y
	c.t = T

	dx, dy := calcDxy(c.t, crackStartStep)
	c.x += dx
	c.y += dy

	c.startX = c.x
	c.startY = c.y
}

func (c *Crack) move(s *Substrate) {
	dx, dy := calcDxy(c.t, crackMoveStep)
	c.x += dx
	c.y += dy

	cx := int(c.x + randRange(-boundJitter, boundJitter))
	cy := int(c.y + randRange(-boundJitter, boundJitter))

	c.regionColor(s)

	s.drawPointAlpha(int(c.x+randRange(-boundJitter, boundJitter)), int(c.y+randRange(-boundJitter, boundJitter)), color.NRGBA{0, 0, 0, crackAlpha})

	if s.inBounds(cx, cy) {
		curr := s.getAngle(cx, cy)
		if curr > crackThreshold || angleDiff(curr, c.t) < 5 {
			s.setAngle(cx, cy, c.t)
		} else if angleDiff(curr, c.t) > 2 {
			s.recordSegment(c.startX, c.startY, c.x, c.y)
			c.findStart(s)
			s.makeCrack()
		}
	} else {
		s.recordSegment(c.startX, c.startY, c.x, c.y)
		c.findStart(s)
		s.makeCrack()
	}
}

func (c *Crack) render(s *Substrate, x, y, ox, oy float64) {
	c.grain = gart.Clamp(c.grain+randRange(-grainModDelta, grainModDelta), 0, 1.0)

	w := c.grain / float64(grains-1)

	r, g, b, _ := c.color.RGBA()
	r8 := uint8(r >> 8)
	g8 := uint8(g >> 8)
	b8 := uint8(b >> 8)

	for i := 0; i < grains; i++ {
		a := 0.1 - float64(i)/float64(grains*10)
		if a < 0 {
			a = 0
		}
		a8 := uint8(a * 255)

		siniw := math.Sin(math.Sin(float64(i) * w))
		px := int(ox + (x-ox)*siniw)
		py := int(oy + (y-oy)*siniw)
		s.drawPointAlpha(px, py, color.NRGBA{R: r8, G: g8, B: b8, A: a8})
	}
}

func takeColors(fname string) (color.Palette, error) {
	reader, err := os.Open(fname)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	m, _, err := image.Decode(reader)
	if err != nil {
		return nil, err
	}
	bounds := m.Bounds()
	colorMap := make(map[color.Color]int, 512)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			col := m.At(x, y)
			colorMap[col]++
		}
	}
	pal := make(color.Palette, 0, len(colorMap))
	for key := range colorMap {
		r, g, b, _ := key.RGBA()
		pal = append(pal, color.NRGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 255})
		if len(pal) >= maxPal {
			break
		}
	}
	return pal, nil
}

func calcDxy(angle degrees, mag float64) (dx, dy float64) {
	sin, cos := math.Sincos(gart.Radians(float64(angle)))
	return mag * cos, mag * sin
}

func randRange(low, high float64) float64 {
	if high < low {
		low, high = high, low
	}
	return rand.Float64()*(high-low) + low
}

func angleDiff(ang1, ang2 degrees) float64 {
	d := math.Abs(float64(ang1 - ang2))
	d = math.Mod(d, 360)
	if d > 180 {
		d = 360 - d
	}
	return d
}

// ----------------------------------------------------------------------------
// Web UI Server & Handlers
// ----------------------------------------------------------------------------

type substrateServer struct {
	mu          sync.RWMutex
	seedHex     string
	palettePath string
	iterations  int

	ctx        *gart.Context
	seed       gart.Seed
	sub        *Substrate
	pngBytes   []byte
	lastSaved  string
	generation int
}

func newSubstrateServer(seedHex, palettePath string, iters int) *substrateServer {
	s := &substrateServer{
		seedHex:     seedHex,
		palettePath: palettePath,
		iterations:  iters,
	}
	s.regenerateLocked(seedHex)
	return s
}

func (s *substrateServer) regenerateLocked(hexSeed string) error {
	ctx, g, sub, err := generateSubstrate(hexSeed, s.palettePath, s.iterations)
	if err != nil {
		return err
	}
	s.ctx = ctx
	s.seed = g
	s.sub = sub
	s.seedHex = fmt.Sprintf("%x", g.GetSeed())
	s.generation++

	var buf bytes.Buffer
	if err := png.Encode(&buf, sub.img); err != nil {
		return err
	}
	s.pngBytes = buf.Bytes()
	s.lastSaved = ""
	return nil
}

func (s *substrateServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/image", s.handleImage)
	mux.HandleFunc("/api/random", s.handleRandom)
	mux.HandleFunc("/api/update", s.handleUpdate)
	mux.HandleFunc("/api/save", s.handleSave)
	mux.HandleFunc("/api/save-svg", s.handleSaveSVG)
	mux.HandleFunc("/api/svg", s.handleGetSVG)
	return mux
}

func (s *substrateServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(indexHTML))
}

type statusResponse struct {
	Seed              string   `json:"seed"`
	Palette           string   `json:"palette"`
	Iterations        int      `json:"iterations"`
	LastSaved         string   `json:"lastSaved"`
	Generation        int      `json:"generation"`
	Segments          int      `json:"segments"`
	AvailablePalettes []string `json:"availablePalettes"`
}

func (s *substrateServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	resp := statusResponse{
		Seed:              s.seedHex,
		Palette:           s.palettePath,
		Iterations:        s.iterations,
		LastSaved:         s.lastSaved,
		Generation:        s.generation,
		Segments:          len(s.sub.segments),
		AvailablePalettes: listPalettes(),
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func (s *substrateServer) handleImage(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(s.pngBytes)
}

func (s *substrateServer) handleRandom(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.regenerateLocked(""); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"seed":       s.seedHex,
		"generation": s.generation,
		"segments":   len(s.sub.segments),
	})
}

type updateRequest struct {
	Seed       string `json:"seed"`
	Palette    string `json:"palette"`
	Iterations int    `json:"iterations"`
}

func (s *substrateServer) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req updateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if req.Palette != "" {
		s.palettePath = req.Palette
	}
	if req.Iterations > 0 {
		s.iterations = req.Iterations
	}

	seedToUse := s.seedHex
	if req.Seed != "" {
		seedToUse = req.Seed
	}

	if err := s.regenerateLocked(seedToUse); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"seed":       s.seedHex,
		"generation": s.generation,
		"segments":   len(s.sub.segments),
	})
}

func (s *substrateServer) handleSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	filename := s.seed.GetFilename("samples/substrate-", ".png")
	if err := s.seed.SafeWrite(s.ctx, "samples/substrate-", ".png"); err != nil {
		http.Error(w, fmt.Sprintf("Failed to save PNG: %v", err), http.StatusInternalServerError)
		return
	}
	s.lastSaved = filename

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"filename": filename,
	})
}

func (s *substrateServer) handleSaveSVG(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg := defaultAxiDrawConfig("letter", 0.3)
	svgCtx := s.sub.generateAxiDrawSVG(cfg)
	filename := s.seed.GetFilename("samples/substrate-", ".svg")
	if err := s.seed.SafeWrite(svgCtx, "samples/substrate-", ".svg"); err != nil {
		http.Error(w, fmt.Sprintf("Failed to save AxiDraw SVG: %v", err), http.StatusInternalServerError)
		return
	}
	s.lastSaved = filename

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"filename": filename,
		"segments": len(s.sub.segments),
	})
}

func (s *substrateServer) handleGetSVG(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cfg := defaultAxiDrawConfig("letter", 0.3)
	svgCtx := s.sub.generateAxiDrawSVG(cfg)

	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"substrate-%s.svg\"", s.seedHex))
	if err := svgCtx.WriteSVGWriter(w); err != nil {
		http.Error(w, fmt.Sprintf("Failed to render SVG: %v", err), http.StatusInternalServerError)
	}
}

func listPalettes() []string {
	matches, _ := filepath.Glob("*.jpg")
	pngs, _ := filepath.Glob("*.png")
	for _, p := range pngs {
		if !strings.HasPrefix(p, "samples") {
			matches = append(matches, p)
		}
	}
	return matches
}

func openBrowser(url string) {
	time.Sleep(200 * time.Millisecond)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	}
	if cmd != nil {
		_ = cmd.Start()
	}
}

// ----------------------------------------------------------------------------
// Embedded Single-Page HTML UI with Native Web Components
// ----------------------------------------------------------------------------

const indexHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>Substrate Studio (AxiDraw V3)</title>
  <style>
    :root {
      --bg-dark: #121316;
      --panel-bg: #1e2025;
      --border-color: #2e323b;
      --text-main: #f0f2f5;
      --text-muted: #9ba1b0;
      --primary: #3b82f6;
      --primary-hover: #2563eb;
      --success: #10b981;
      --success-hover: #059669;
      --plotter: #8b5cf6;
      --plotter-hover: #7c3aed;
    }
    * { box-sizing: border-box; margin: 0; padding: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; }
    body {
      background-color: var(--bg-dark);
      color: var(--text-main);
      min-height: 100vh;
      display: flex;
      flex-direction: column;
    }
    header {
      background: var(--panel-bg);
      border-bottom: 1px solid var(--border-color);
      padding: 12px 24px;
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 16px;
    }
    .title-group {
      display: flex;
      align-items: center;
      gap: 12px;
    }
    .title-group h1 {
      font-size: 1.15rem;
      font-weight: 600;
      letter-spacing: -0.01em;
    }
    .seed-badge {
      font-family: monospace;
      font-size: 0.85rem;
      background: #0f1013;
      border: 1px solid var(--border-color);
      padding: 4px 8px;
      border-radius: 4px;
      color: var(--primary);
      cursor: pointer;
      user-select: all;
    }
    .toolbar {
      display: flex;
      align-items: center;
      gap: 16px;
      flex-wrap: wrap;
    }
    .control-item {
      display: flex;
      align-items: center;
      gap: 8px;
      font-size: 0.85rem;
      color: var(--text-muted);
    }
    select, input[type="text"], input[type="range"] {
      background: #0f1013;
      border: 1px solid var(--border-color);
      color: var(--text-main);
      padding: 6px 10px;
      border-radius: 6px;
      font-size: 0.85rem;
      outline: none;
    }
    select:focus, input[type="text"]:focus {
      border-color: var(--primary);
    }
    .actions {
      display: flex;
      gap: 8px;
    }
    main {
      flex: 1;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 24px;
      overflow: auto;
    }
    .art-frame {
      position: relative;
      background: #f5f5f5;
      padding: 8px;
      border-radius: 6px;
      box-shadow: 0 10px 30px rgba(0,0,0,0.6);
      max-width: 100%;
      max-height: 85vh;
      display: flex;
    }
    .art-frame img {
      max-width: 100%;
      max-height: 80vh;
      height: auto;
      display: block;
      border-radius: 3px;
    }
    .loader-overlay {
      position: absolute;
      inset: 8px;
      background: rgba(18, 19, 22, 0.7);
      display: flex;
      flex-direction: column;
      align-items: center;
      justify-content: center;
      gap: 12px;
      opacity: 0;
      pointer-events: none;
      transition: opacity 0.2s ease;
      border-radius: 3px;
      color: white;
      font-weight: 500;
    }
    .loader-overlay.active {
      opacity: 1;
      pointer-events: auto;
    }
    .spinner {
      width: 36px;
      height: 36px;
      border: 3px solid rgba(255,255,255,0.2);
      border-top-color: var(--primary);
      border-radius: 50%;
      animation: spin 0.8s linear infinite;
    }
    @keyframes spin { to { transform: rotate(360deg); } }
    
    /* Native Web Component: action-button */
    action-button button {
      border: none;
      border-radius: 6px;
      padding: 8px 14px;
      font-size: 0.85rem;
      font-weight: 500;
      color: white;
      cursor: pointer;
      display: inline-flex;
      align-items: center;
      gap: 6px;
      transition: background 0.15s, opacity 0.15s;
    }
    action-button button:disabled { opacity: 0.5; cursor: not-allowed; }
    action-button[variant="primary"] button { background: var(--primary); }
    action-button[variant="primary"] button:hover:not(:disabled) { background: var(--primary-hover); }
    action-button[variant="success"] button { background: var(--success); }
    action-button[variant="success"] button:hover:not(:disabled) { background: var(--success-hover); }
    action-button[variant="plotter"] button { background: var(--plotter); }
    action-button[variant="plotter"] button:hover:not(:disabled) { background: var(--plotter-hover); }
    action-button kbd {
      background: rgba(0,0,0,0.25);
      border-radius: 3px;
      padding: 2px 5px;
      font-size: 0.7rem;
      font-family: monospace;
      color: rgba(255,255,255,0.85);
    }

    /* Native Web Component: toast-alert */
    toast-alert {
      position: fixed;
      bottom: 24px;
      right: 24px;
      background: #1e293b;
      border: 1px solid #334155;
      color: #f8fafc;
      padding: 12px 18px;
      border-radius: 8px;
      font-size: 0.85rem;
      box-shadow: 0 4px 12px rgba(0,0,0,0.4);
      transform: translateY(20px);
      opacity: 0;
      pointer-events: none;
      transition: all 0.25s ease;
      z-index: 100;
    }
    toast-alert.show {
      transform: translateY(0);
      opacity: 1;
      pointer-events: auto;
    }
  </style>
</head>
<body>

  <header>
    <div class="title-group">
      <h1>Substrate Studio</h1>
      <span class="seed-badge" id="seed-badge" title="Click to copy hex seed">...</span>
    </div>

    <div class="toolbar">
      <div class="control-item">
        <label for="palette-select">Palette:</label>
        <select id="palette-select"></select>
      </div>

      <div class="control-item">
        <label for="iters-range">Density:</label>
        <input type="range" id="iters-range" min="400" max="2800" step="100" value="1200">
        <span id="iters-display" style="min-width: 36px;">1200</span>
      </div>

      <div class="actions">
        <action-button id="btn-random" variant="primary" icon="🎲" kbd="Space">New Random</action-button>
        <action-button id="btn-save" variant="success" icon="💾" kbd="S">Save PNG</action-button>
        <action-button id="btn-save-svg" variant="plotter" icon="📐" kbd="V">AxiDraw SVG</action-button>
      </div>
    </div>
  </header>

  <main>
    <div class="art-frame">
      <img id="art-img" alt="Substrate Canvas">
      <div class="loader-overlay" id="loader">
        <div class="spinner"></div>
        <span>Generating substrate...</span>
      </div>
    </div>
  </main>

  <toast-alert id="toast"></toast-alert>

  <script>
    // Custom Native Web Component: action-button
    class ActionButton extends HTMLElement {
      connectedCallback() {
        const icon = this.getAttribute('icon') || '';
        const kbd = this.getAttribute('kbd') || '';
        const label = this.textContent.trim();
        this.innerHTML = '<button type="button">' +
          (icon ? '<span>' + icon + '</span>' : '') +
          '<span>' + label + '</span>' +
          (kbd ? '<kbd>' + kbd + '</kbd>' : '') +
          '</button>';
        this.btn = this.querySelector('button');
        this.btn.addEventListener('click', () => {
          this.dispatchEvent(new CustomEvent('action', { bubbles: true }));
        });
      }
      set disabled(val) {
        if (this.btn) this.btn.disabled = val;
      }
    }
    customElements.define('action-button', ActionButton);

    // Custom Native Web Component: toast-alert
    class ToastAlert extends HTMLElement {
      show(msg) {
        this.textContent = msg;
        this.classList.add('show');
        clearTimeout(this._timer);
        this._timer = setTimeout(() => this.classList.remove('show'), 4000);
      }
    }
    customElements.define('toast-alert', ToastAlert);

    // App state & UI coordination
    const artImg = document.getElementById('art-img');
    const loader = document.getElementById('loader');
    const seedBadge = document.getElementById('seed-badge');
    const paletteSelect = document.getElementById('palette-select');
    const itersRange = document.getElementById('iters-range');
    const itersDisplay = document.getElementById('iters-display');
    const btnRandom = document.getElementById('btn-random');
    const btnSave = document.getElementById('btn-save');
    const btnSaveSVG = document.getElementById('btn-save-svg');
    const toast = document.getElementById('toast');

    let currentGeneration = 0;

    async function fetchStatus() {
      const res = await fetch('/api/status');
      const data = await res.json();
      seedBadge.textContent = 'Seed: ' + data.seed;
      itersRange.value = data.iterations;
      itersDisplay.textContent = data.iterations;

      paletteSelect.innerHTML = '';
      data.availablePalettes.forEach(p => {
        const opt = document.createElement('option');
        opt.value = p;
        opt.textContent = p;
        if (p === data.palette) opt.selected = true;
        paletteSelect.appendChild(opt);
      });
      reloadImage(data.generation);
    }

    function reloadImage(gen) {
      loader.classList.add('active');
      btnRandom.disabled = true;
      btnSave.disabled = true;
      btnSaveSVG.disabled = true;
      currentGeneration = gen;
      artImg.onload = () => {
        loader.classList.remove('active');
        btnRandom.disabled = false;
        btnSave.disabled = false;
        btnSaveSVG.disabled = false;
      };
      artImg.src = '/api/image?t=' + gen;
    }

    async function triggerRandom() {
      loader.classList.add('active');
      btnRandom.disabled = true;
      const res = await fetch('/api/random', { method: 'POST' });
      const data = await res.json();
      seedBadge.textContent = 'Seed: ' + data.seed;
      reloadImage(data.generation);
      toast.show('New random substrate generated (' + data.segments + ' vector paths)');
    }

    async function triggerSave() {
      btnSave.disabled = true;
      const res = await fetch('/api/save', { method: 'POST' });
      const data = await res.json();
      btnSave.disabled = false;
      toast.show('Saved PNG: ' + data.filename);
    }

    async function triggerSaveSVG() {
      btnSaveSVG.disabled = true;
      const res = await fetch('/api/save-svg', { method: 'POST' });
      const data = await res.json();
      btnSaveSVG.disabled = false;
      toast.show('Saved AxiDraw SVG: ' + data.filename + ' (' + data.segments + ' strokes)');
    }

    async function triggerUpdate() {
      loader.classList.add('active');
      const payload = {
        palette: paletteSelect.value,
        iterations: parseInt(itersRange.value, 10)
      };
      const res = await fetch('/api/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      const data = await res.json();
      seedBadge.textContent = 'Seed: ' + data.seed;
      reloadImage(data.generation);
    }

    btnRandom.addEventListener('action', triggerRandom);
    btnSave.addEventListener('action', triggerSave);
    btnSaveSVG.addEventListener('action', triggerSaveSVG);

    paletteSelect.addEventListener('change', triggerUpdate);
    itersRange.addEventListener('input', () => {
      itersDisplay.textContent = itersRange.value;
    });
    itersRange.addEventListener('change', triggerUpdate);

    seedBadge.addEventListener('click', () => {
      const seedVal = seedBadge.textContent.replace('Seed: ', '').trim();
      navigator.clipboard.writeText(seedVal);
      toast.show('Copied seed to clipboard: ' + seedVal);
    });

    // Keyboard shortcuts
    window.addEventListener('keydown', (e) => {
      if (e.target.tagName === 'INPUT' || e.target.tagName === 'SELECT') return;
      if (e.code === 'Space' || e.key === 'n' || e.key === 'N') {
        e.preventDefault();
        triggerRandom();
      } else if (e.key === 's' || e.key === 'S' || e.key === 'Enter') {
        e.preventDefault();
        triggerSave();
      } else if (e.key === 'v' || e.key === 'V') {
        e.preventDefault();
        triggerSaveSVG();
      }
    });

    fetchStatus();
  </script>
</body>
</html>
`
