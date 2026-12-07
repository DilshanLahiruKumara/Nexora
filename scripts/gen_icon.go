//go:build ignore

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "gen_icon failed: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	sizes := []int{16, 32, 48, 64, 128, 256}
	frames := make([][]byte, 0, len(sizes))

	for _, sz := range sizes {
		img := renderLogo(sz)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return fmt.Errorf("encode %dx%d png: %w", sz, sz, err)
		}
		frames = append(frames, buf.Bytes())
	}

	if err := os.MkdirAll("assets", 0o755); err != nil {
		return err
	}
	if err := writeICO(filepath.Join("assets", "nexora.ico"), sizes, frames); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join("assets", "nexora-256.png"), frames[len(frames)-1], 0o644); err != nil {
		return err
	}

	extIconsDir := filepath.Join("extensions", "browser", "icons")
	if err := os.MkdirAll(extIconsDir, 0o755); err != nil {
		return err
	}
	extTargets := map[int]string{
		16:  filepath.Join(extIconsDir, "icon-16.png"),
		48:  filepath.Join(extIconsDir, "icon-48.png"),
		128: filepath.Join(extIconsDir, "icon-128.png"),
	}
	for idx, sz := range sizes {
		if target, ok := extTargets[sz]; ok {
			if err := os.WriteFile(target, frames[idx], 0o644); err != nil {
				return err
			}
		}
	}

	fmt.Println("Generated assets/nexora.ico, assets/nexora-256.png, and extensions/browser/icons/icon-{16,48,128}.png")
	return nil
}

func writeICO(path string, sizes []int, pngFrames [][]byte) error {
	var out bytes.Buffer
	// ICONDIR: Reserved(2)=0, Type(2)=1 (ICO), Count(2)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(sizes)))

	offset := uint32(6 + 16*len(sizes))
	for i, sz := range sizes {
		var w, h uint8
		if sz < 256 {
			w = uint8(sz)
			h = uint8(sz)
		}
		dataLen := uint32(len(pngFrames[i]))
		out.WriteByte(w)                                       // bWidth (0 => 256)
		out.WriteByte(h)                                       // bHeight (0 => 256)
		out.WriteByte(0)                                       // bColorCount
		out.WriteByte(0)                                       // bReserved
		_ = binary.Write(&out, binary.LittleEndian, uint16(1)) // wPlanes
		_ = binary.Write(&out, binary.LittleEndian, uint16(32))
		_ = binary.Write(&out, binary.LittleEndian, dataLen)
		_ = binary.Write(&out, binary.LittleEndian, offset)
		offset += dataLen
	}
	for _, frame := range pngFrames {
		out.Write(frame)
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}

func renderLogo(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 4 // 4x4 supersampling for crisp anti-aliased edges at every size
	inv := 1.0 / float64(size*ss)
	pixelRadius := 1.0 / float64(size)

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < ss; sy++ {
				y := (float64(py*ss+sy) + 0.5) * inv
				for sx := 0; sx < ss; sx++ {
					x := (float64(px*ss+sx) + 0.5) * inv
					r, g, b, a := samplePixel(x, y, pixelRadius)
					rSum += r * a
					gSum += g * a
					bSum += b * a
					aSum += a
				}
			}
			samples := float64(ss * ss)
			alpha := aSum / samples
			var rr, gg, bb uint8
			if aSum > 1e-6 {
				rr = clampByte((rSum / aSum) * 255.0)
				gg = clampByte((gSum / aSum) * 255.0)
				bb = clampByte((bSum / aSum) * 255.0)
			}
			img.SetNRGBA(px, py, color.NRGBA{
				R: rr,
				G: gg,
				B: bb,
				A: clampByte(alpha * 255.0),
			})
		}
	}
	return img
}

func samplePixel(x, y, pxRadius float64) (r, g, b, a float64) {
	// Outer rounded rectangle badge in [0.04..0.96]
	dBox := sdRoundedBox(x-0.5, y-0.5, 0.45, 0.45, 0.19)
	if dBox > pxRadius {
		return 0, 0, 0, 0
	}
	bgAlpha := smoothStep(pxRadius, -pxRadius, dBox)

	// Deep slate-navy background with radial cyan/emerald glow
	tGrad := clamp01(y*0.85 + x*0.15)
	bgR := lerp(0.043, 0.067, tGrad) // #0B111E -> #111D35
	bgG := lerp(0.067, 0.114, tGrad)
	bgB := lerp(0.118, 0.208, tGrad)

	// Subtle top-center cyan aura
	dxGlow := x - 0.5
	dyGlow := y - 0.34
	glow := math.Exp(-(dxGlow*dxGlow+dyGlow*dyGlow)*8.5) * 0.22
	bgR = clamp01(bgR + glow*0.05)
	bgG = clamp01(bgG + glow*0.72)
	bgB = clamp01(bgB + glow*0.95)

	// Crisp border ring inside the badge edge
	borderDist := math.Abs(dBox + 0.018)
	borderMask := smoothStep(0.018+pxRadius*0.5, 0.0, borderDist)
	borderR := lerp(0.024, 0.063, x)
	borderG := lerp(0.714, 0.725, x)
	borderB := lerp(0.831, 0.506, x)
	bgR = lerp(bgR, borderR, borderMask*0.65)
	bgG = lerp(bgG, borderG, borderMask*0.65)
	bgB = lerp(bgB, borderB, borderMask*0.65)

	// Dual converging multi-NIC streams into central download arrow:
	// Left stream (Cyan #06B6D4 -> #38BDF8)
	dLeft1 := sdSegment(x, y, 0.25, 0.24, 0.25, 0.50, 0.042)
	dLeft2 := sdSegment(x, y, 0.25, 0.27, 0.50, 0.62, 0.040)
	leftDist := math.Min(dLeft1, dLeft2)
	leftCov := smoothStep(pxRadius*0.85, -pxRadius*0.85, leftDist)

	// Right stream (Emerald #10B981 -> #34D399)
	dRight1 := sdSegment(x, y, 0.75, 0.24, 0.75, 0.50, 0.042)
	dRight2 := sdSegment(x, y, 0.75, 0.27, 0.50, 0.62, 0.040)
	rightDist := math.Min(dRight1, dRight2)
	rightCov := smoothStep(pxRadius*0.85, -pxRadius*0.85, rightDist)

	// Central vertical shaft & arrow chevron (bright cyan-white core)
	dShaft := sdSegment(x, y, 0.50, 0.21, 0.50, 0.65, 0.046)
	dChevL := sdSegment(x, y, 0.34, 0.50, 0.50, 0.67, 0.045)
	dChevR := sdSegment(x, y, 0.66, 0.50, 0.50, 0.67, 0.045)
	coreDist := math.Min(dShaft, math.Min(dChevL, dChevR))
	coreCov := smoothStep(pxRadius*0.85, -pxRadius*0.85, coreDist)

	// Sleek bottom download dock bar
	dTray := sdSegment(x, y, 0.25, 0.77, 0.75, 0.77, 0.036)
	trayCov := smoothStep(pxRadius*0.85, -pxRadius*0.85, dTray)

	curR, curG, curB := bgR, bgG, bgB
	if leftCov > 0 {
		curR = lerp(curR, 0.024, leftCov)
		curG = lerp(curG, 0.714, leftCov)
		curB = lerp(curB, 0.831, leftCov)
	}
	if rightCov > 0 {
		curR = lerp(curR, 0.063, rightCov)
		curG = lerp(curG, 0.725, rightCov)
		curB = lerp(curB, 0.506, rightCov)
	}
	if trayCov > 0 {
		tBar := clamp01((x - 0.25) / 0.50)
		barR := lerp(0.024, 0.063, tBar)
		barG := lerp(0.714, 0.725, tBar)
		barB := lerp(0.831, 0.506, tBar)
		curR = lerp(curR, barR, trayCov)
		curG = lerp(curG, barG, trayCov)
		curB = lerp(curB, barB, trayCov)
	}
	if coreCov > 0 {
		// Bright sky-white gradient along central arrow
		tCore := clamp01((y - 0.20) / 0.48)
		cR := lerp(0.94, 0.22, tCore)
		cG := lerp(0.98, 0.74, tCore)
		cB := lerp(1.00, 0.97, tCore)
		curR = lerp(curR, cR, coreCov)
		curG = lerp(curG, cG, coreCov)
		curB = lerp(curB, cB, coreCov)
	}

	return curR, curG, curB, bgAlpha
}

func sdRoundedBox(px, py, bx, by, r float64) float64 {
	qx := math.Abs(px) - bx + r
	qy := math.Abs(py) - by + r
	outside := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}

func sdSegment(px, py, ax, ay, bx, by, r float64) float64 {
	pax := px - ax
	pay := py - ay
	bax := bx - ax
	bay := by - ay
	denom := bax*bax + bay*bay
	h := 0.0
	if denom > 0 {
		h = clamp01((pax*bax + pay*bay) / denom)
	}
	return math.Hypot(pax-bax*h, pay-bay*h) - r
}

func smoothStep(e0, e1, x float64) float64 {
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
