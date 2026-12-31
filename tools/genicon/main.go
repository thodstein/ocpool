// Генератор иконок приложения OCPool (PNG для go-winres).
// Запуск: go run ./tools/genicon
package main

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	outDir := filepath.Join("cmd", "ocpool", "winres")
	if len(os.Args) > 1 {
		outDir = os.Args[1]
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatal(err)
	}
	if err := writeIcon(filepath.Join(outDir, "icon.png"), 256); err != nil {
		fatal(err)
	}
	if err := writeIcon(filepath.Join(outDir, "icon16.png"), 16); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	_, _ = os.Stderr.WriteString("genicon: " + err.Error() + "\n")
	os.Exit(1)
}

func writeIcon(path string, size int) error {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	cx, cy := s/2, s/2
	rOuter := s * 0.46
	rRing := s * 0.33
	rInner := s * 0.17
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
			d := math.Sqrt(dx*dx + dy*dy)
			var c color.RGBA
			switch {
			case d <= rOuter:
				// Градиент индиго → циан по диагонали.
				t := (float64(x) + float64(y)) / (2 * s)
				c = color.RGBA{
					R: uint8(99 + (6-99)*t),
					G: uint8(102 + (182-102)*t),
					B: uint8(241 + (212-241)*t),
					A: 255,
				}
				if d > rRing && d <= rOuter-0.4 {
					c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
				}
				if d <= rRing && d > rRing-s*0.045 {
					c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
				}
				if d <= rInner {
					c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
				}
			default:
				c = color.RGBA{A: 0}
			}
			img.SetRGBA(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
