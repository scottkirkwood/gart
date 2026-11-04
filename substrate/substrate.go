// Stolen from Substrate Watercolor, J Tarbell, June 2004
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/rand"
	"os"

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
	maxnum         = 256 // Maximum number of concurrent cracks
	maxPal         = 512 // Maximum palette colors
	startingCracks = 10  // Initial cracks created at startup
	initialSeeds   = 16  // Random seed points placed on the grid
	drawIterations = 2800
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

var (
	seedFlag = flag.String("seed", "", "Hex value for the seed to use")
)

func main() {
	flag.Parse()
	g, err := gart.Init(*seedFlag)
	if err != nil {
		fmt.Printf("Unable to set the seed: %v\n", err)
	}
	ctx := gart.NewContext(width, height)
	ctx.SetFillColor(color.Gray{bgColor})
	ctx.FillRect(0, 0, width, height)
	ctx.SetStrokeColor(color.Black)
	ctx.SetStrokeWidth(defaultLineWidth)

	palette, err := takeColors("pollockShimmering.jpg")
	if err != nil {
		fmt.Printf("Unable get palette: %v\n", err)
		return
	}
	fmt.Printf("Num colors %d\n", len(palette))

	s := newSubstrate(ctx, dimx, dimy, maxnum, palette)
	s.begin()
	s.draw()

	// Blit the simulated watercolor substrate raster buffer to canvas context
	ctx.DrawImage(0, 0, s.img, dpmm)

	if true {
		if err := g.SafeWrite(ctx, "samples/substrate-", ".png"); err != nil {
			fmt.Printf("Unable write image: %v\n", err)
			return
		}
	} else {
		if err := g.SafeWrite(ctx, "samples/substrate-", ".svg"); err != nil {
			fmt.Printf("Unable write image: %v\n", err)
			return
		}
	}
}

type Substrate struct {
	ctx   *gart.Context
	cgrid []degrees
	img   *image.RGBA

	cracks             []*Crack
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
		goodcolor: palette,
		dimx:      dimx,
		dimy:      dimy,
		maxnum:    maxnum,
	}
}

func (s *Substrate) begin() {
	// Erase crack grid
	for y := 0; y < s.dimy; y++ {
		for x := 0; x < s.dimx; x++ {
			s.setAngle(x, y, emptyAngle)
		}
	}
	// Make random crack seeds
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

func (s *Substrate) draw() {
	for i := 0; i < drawIterations; i++ {
		for n := 0; n < len(s.cracks); n++ {
			s.cracks[n].move(s)
		}
	}
}

func (s *Substrate) makeCrack() {
	if len(s.cracks) < s.maxnum {
		s.cracks = append(s.cracks, newCrack(s))
	}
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
	x, y  float64
	t     degrees     // direction of travel in degrees
	color color.Color // Color
	grain float64     // Grain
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

	// Find extents of open space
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
	// Render sand painter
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
}

func (c *Crack) move(s *Substrate) {
	dx, dy := calcDxy(c.t, crackMoveStep)
	c.x += dx
	c.y += dy

	cx := int(c.x + randRange(-boundJitter, boundJitter))
	cy := int(c.y + randRange(-boundJitter, boundJitter))

	// Draw sand painter
	c.regionColor(s)

	// Draw black crack point with alpha
	s.drawPointAlpha(int(c.x+randRange(-boundJitter, boundJitter)), int(c.y+randRange(-boundJitter, boundJitter)), color.NRGBA{0, 0, 0, crackAlpha})

	if s.inBounds(cx, cy) {
		curr := s.getAngle(cx, cy)
		if curr > crackThreshold || angleDiff(curr, c.t) < 5 {
			s.setAngle(cx, cy, c.t)
		} else if angleDiff(curr, c.t) > 2 {
			c.findStart(s)
			s.makeCrack()
		}
	} else {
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
