package main

import (
	"image/color"
	"math"
	"math/rand"
	"testing"

	"github.com/scottkirkwood/gart"
)

// TestGrainModulation demonstrates that clamping the delta (the old bug)
// prevents grain from decreasing and causes it to explode, whereas clamping
// the accumulated grain keeps it within [0.0, 1.0].
func TestGrainModulation(t *testing.T) {
	// Simulate the old buggy modulation:
	// c.grain += gart.Clamp(delta, 0, 1.0)
	buggyGrain := 0.05
	for i := 0; i < 100; i++ {
		delta := -0.04 // negative delta
		buggyGrain += gart.Clamp(delta, 0, 1.0)
	}
	// Under the bug, negative deltas are clamped to 0, so buggyGrain never decreased.
	if buggyGrain < 0.05 {
		t.Errorf("expected buggy grain not to decrease due to delta clamping, got %v", buggyGrain)
	}

	// Correct modulation:
	grain := 0.05
	r := rand.New(rand.NewSource(12345))
	for i := 0; i < 2000; i++ {
		delta := (r.Float64() - 0.5) * 0.1 // [-0.05, 0.05]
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

	// Place a crack at (2, 2) traveling at -1 degrees
	crackAngle := degrees(-1)
	s.setAngle(2, 2, crackAngle)

	// In the original code (emptyAngle = -1), getAngle(2, 2) == emptyAngle is TRUE,
	// meaning the crack was mistaken for empty space!
	got := s.getAngle(2, 2)
	if emptyAngle == -1 && got == emptyAngle {
		t.Logf("CONFIRMED BUG: crack angle %d collides with emptyAngle %d", crackAngle, emptyAngle)
	}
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
	// 16 seeds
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
		{359, 1, 2}, // wrap-around difference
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
		color.NRGBA{200, 50, 50, 255},  // Red
		color.NRGBA{50, 150, 200, 255}, // Blue
		color.NRGBA{220, 180, 60, 255}, // Yellow
	}
	s := newSubstrate(nil, 200, 150, 32, pal)
	s.begin()
	// Run 200 steps
	for i := 0; i < 200; i++ {
		for n := 0; n < len(s.cracks); n++ {
			s.cracks[n].move(&s)
		}
	}

	maxColorDiff := 0
	nonBackgroundCount := 0
	for y := 0; y < s.dimy; y++ {
		for x := 0; x < s.dimx; x++ {
			off := s.img.PixOffset(x, y)
			r := int(s.img.Pix[off])
			g := int(s.img.Pix[off+1])
			b := int(s.img.Pix[off+2])
			if r != 245 || g != 245 || b != 245 {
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
