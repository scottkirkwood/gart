package main

import (
	"bytes"
	"encoding/json"
	"image/color"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/scottkirkwood/gart"
)

// TestGrainModulation demonstrates that clamping the delta (the old bug)
// prevents grain from decreasing and causes it to explode, whereas clamping
// the accumulated grain keeps it within [0.0, 1.0].
func TestGrainModulation(t *testing.T) {
	buggyGrain := 0.05
	for i := 0; i < 100; i++ {
		delta := -0.04
		buggyGrain += gart.Clamp(delta, 0, 1.0)
	}
	if buggyGrain < 0.05 {
		t.Errorf("expected buggy grain not to decrease due to delta clamping, got %v", buggyGrain)
	}

	grain := 0.05
	r := rand.New(rand.NewSource(12345))
	for i := 0; i < 2000; i++ {
		delta := (r.Float64() - 0.5) * 0.1
		grain = gart.Clamp(grain+delta, 0, 1.0)
		if grain < 0.0 || grain > 1.0 {
			t.Fatalf("grain out of bounds [0.0, 1.0]: got %v", grain)
		}
	}
}

// TestEmptyAngleCollision demonstrates that with emptyAngle = -1,
// any crack traveling at angle -1 is erroneously considered empty space.
func TestEmptyAngleCollision(t *testing.T) {
	s := Substrate{
		cgrid: make([]degrees, 10*10),
		dimx:  10,
		dimy:  10,
	}
	for i := range s.cgrid {
		s.cgrid[i] = emptyAngle
	}

	crackAngle := degrees(-1)
	s.setAngle(2, 2, crackAngle)

	got := s.getAngle(2, 2)
	if got == emptyAngle {
		t.Errorf("crack angle %d collided with emptyAngle %d", crackAngle, emptyAngle)
	}
}

// TestFindRandomPointSuccess verifies that on a fresh grid with initial seeds,
// findRandomPoint successfully finds a seed instead of failing 99%% of the time.
func TestFindRandomPointSuccess(t *testing.T) {
	rand.Seed(42)
	s := Substrate{
		cgrid: make([]degrees, dimx*dimy),
		dimx:  dimx,
		dimy:  dimy,
	}
	for i := range s.cgrid {
		s.cgrid[i] = emptyAngle
	}
	for k := 0; k < 16; k++ {
		s.cgrid[rand.Intn(dimx*dimy)] = degrees(rand.Intn(360))
	}

	_, _, found := s.findRandomPoint()
	if !found {
		t.Errorf("findRandomPoint failed to find a starting seed on initialized grid")
	}
}

// TestAngleDiff verifies angle difference logic
func TestAngleDiff(t *testing.T) {
	tests := []struct {
		a, b degrees
		want float64
	}{
		{10, 12, 2},
		{12, 10, 2},
		{0, 0, 0},
		{359, 1, 2},
	}
	for _, tt := range tests {
		got := angleDiff(tt.a, tt.b)
		if math.Abs(got-tt.want) > 0.01 {
			t.Errorf("angleDiff(%v, %v) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

// TestSubstrateColorRendering verifies that after running the simulation,
// the resulting image contains colored pixels (R != G or G != B) rather
// than being completely grayscale/black.
func TestSubstrateColorRendering(t *testing.T) {
	rand.Seed(12345)
	pal := color.Palette{
		color.NRGBA{200, 50, 50, 255},
		color.NRGBA{50, 150, 200, 255},
		color.NRGBA{220, 180, 60, 255},
	}
	s := newSubstrate(nil, 200, 150, 32, pal)
	s.begin()
	s.draw(200)

	maxColorDiff := 0
	nonBackgroundCount := 0
	for y := 0; y < s.dimy; y++ {
		for x := 0; x < s.dimx; x++ {
			off := s.img.PixOffset(x, y)
			r := int(s.img.Pix[off])
			g := int(s.img.Pix[off+1])
			b := int(s.img.Pix[off+2])
			if r != bgColor || g != bgColor || b != bgColor {
				nonBackgroundCount++
				diff := int(math.Abs(float64(r-g)) + math.Abs(float64(g-b)))
				if diff > maxColorDiff {
					maxColorDiff = diff
				}
			}
		}
	}

	if nonBackgroundCount == 0 {
		t.Fatalf("expected pixels to be drawn, but entire image is background")
	}
	if maxColorDiff == 0 {
		t.Fatalf("expected colored pixels (R!=G!=B), but all drawn pixels are grayscale (the old bug)")
	}
}

// TestGenerateSubstrate verifies running simulation with seed and custom iterations
func TestGenerateSubstrate(t *testing.T) {
	ctx, g, sub, err := generateSubstrate("12345678", "pollockShimmering.jpg", 100)
	if err != nil {
		t.Fatalf("generateSubstrate failed: %v", err)
	}
	if ctx == nil || sub == nil {
		t.Fatalf("expected non-nil context and substrate")
	}
	if g.GetSeed() == 0 {
		t.Fatalf("expected non-zero seed")
	}
	if sub.img.Bounds().Dx() != dimx || sub.img.Bounds().Dy() != dimy {
		t.Fatalf("unexpected image bounds: %v", sub.img.Bounds())
	}
}

// TestServerEndpoints tests all HTTP routes in the UI server
func TestServerEndpoints(t *testing.T) {
	server := newSubstrateServer("abcdef", "pollockShimmering.jpg", 100)
	handler := server.routes()

	// 1. GET /
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET / returned status %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Substrate Studio") {
		t.Errorf("GET / body missing title")
	}

	// 2. GET /api/status
	req = httptest.NewRequest("GET", "/api/status", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/status returned status %d, want 200", rec.Code)
	}
	var status statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal status error: %v", err)
	}
	if status.Seed == "" || status.Iterations != 100 {
		t.Errorf("unexpected status payload: %+v", status)
	}

	// 3. GET /api/image
	req = httptest.NewRequest("GET", "/api/image", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/image returned status %d, want 200", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("expected image/png content type, got %s", rec.Header().Get("Content-Type"))
	}
	if rec.Body.Len() == 0 {
		t.Errorf("expected non-empty image payload")
	}

	// 4. POST /api/random
	oldSeed := status.Seed
	req = httptest.NewRequest("POST", "/api/random", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("POST /api/random returned status %d, want 200", rec.Code)
	}
	var randResp map[string]interface{}
	json.Unmarshal(rec.Body.Bytes(), &randResp)
	newSeed := randResp["seed"].(string)
	if newSeed == oldSeed {
		t.Errorf("expected new seed after /api/random, got same %s", newSeed)
	}

	// 5. POST /api/update
	updateBody, _ := json.Marshal(updateRequest{Iterations: 150})
	req = httptest.NewRequest("POST", "/api/update", bytes.NewReader(updateBody))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("POST /api/update returned status %d, want 200", rec.Code)
	}

	// 6. POST /api/save
	req = httptest.NewRequest("POST", "/api/save", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("POST /api/save returned status %d, want 200", rec.Code)
	}
	var saveResp map[string]string
	json.Unmarshal(rec.Body.Bytes(), &saveResp)
	savedFile := saveResp["filename"]
	if !strings.HasPrefix(savedFile, "samples/substrate-") {
		t.Errorf("unexpected saved filename %q", savedFile)
	}
	if _, err := os.Stat(savedFile); err == nil {
		os.Remove(savedFile)
	}

	// 7. POST /api/save-svg
	req = httptest.NewRequest("POST", "/api/save-svg", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("POST /api/save-svg returned status %d, want 200", rec.Code)
	}
	var saveSvgResp map[string]interface{}
	json.Unmarshal(rec.Body.Bytes(), &saveSvgResp)
	savedSvg := saveSvgResp["filename"].(string)
	if !strings.HasPrefix(savedSvg, "samples/substrate-") || !strings.HasSuffix(savedSvg, ".svg") {
		t.Errorf("unexpected saved SVG filename %q", savedSvg)
	}
	if _, err := os.Stat(savedSvg); err == nil {
		os.Remove(savedSvg)
	}

	// 8. GET /api/svg
	req = httptest.NewRequest("GET", "/api/svg", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/svg returned status %d, want 200", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "image/svg+xml" {
		t.Errorf("expected image/svg+xml, got %s", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "<svg") || !strings.Contains(rec.Body.String(), "279.4mm") {
		t.Errorf("expected SVG with 279.4mm width in body")
	}
}

// TestGenerateAxiDrawSVG verifies vector path generation and scaling
func TestGenerateAxiDrawSVG(t *testing.T) {
	_, _, sub, err := generateSubstrate("12345678", "pollockShimmering.jpg", 100)
	if err != nil {
		t.Fatalf("generateSubstrate failed: %v", err)
	}
	if len(sub.segments) == 0 {
		t.Fatalf("expected vector crack segments to be recorded")
	}

	cfg := defaultAxiDrawConfig("letter", 0.3)
	svgCtx := sub.generateAxiDrawSVG(cfg)
	if svgCtx == nil {
		t.Fatalf("expected non-nil SVG context")
	}

	var buf bytes.Buffer
	if err := svgCtx.WriteSVGWriter(&buf); err != nil {
		t.Fatalf("WriteSVGWriter failed: %v", err)
	}
	svgContent := buf.String()
	if !strings.Contains(svgContent, "width=\"279.4mm\"") || !strings.Contains(svgContent, "height=\"215.9mm\"") {
		t.Errorf("expected letter size in SVG: got %s", svgContent[:min(len(svgContent), 200)])
	}
	if !strings.Contains(svgContent, "<path") {
		t.Errorf("expected vector path elements in SVG")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
