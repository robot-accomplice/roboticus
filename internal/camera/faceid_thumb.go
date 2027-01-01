package camera

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"math"
)

const (
	faceThumbSize    = 96
	faceThumbQuality = 78
	faceThumbPad     = 1.35 // 35% margin around detected face box so head/chin frame cleanly
)

// cropFaceThumbnailDataURI extracts a square 96x96 JPEG thumbnail around box
// (normalized [x, y, w, h]) and returns it as a data URI. Returns "" if
// jpegBytes is not a valid JPEG or box is degenerate.
func cropFaceThumbnailDataURI(jpegBytes []byte, box [4]float64) string {
	if len(jpegBytes) == 0 || box[2] <= 0 || box[3] <= 0 {
		return ""
	}
	src, err := jpeg.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		return ""
	}
	bounds := src.Bounds()
	imgW := float64(bounds.Dx())
	imgH := float64(bounds.Dy())
	if imgW < 4 || imgH < 4 {
		return ""
	}

	cx := (box[0] + box[2]*0.5) * imgW
	cy := (box[1] + box[3]*0.5) * imgH
	side := math.Max(box[2]*imgW, box[3]*imgH) * faceThumbPad
	if side < 16 {
		side = 16
	}
	maxSide := math.Min(imgW, imgH)
	if side > maxSide {
		side = maxSide
	}

	x0 := cx - side*0.5
	y0 := cy - side*0.5
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x0+side > imgW {
		x0 = imgW - side
	}
	if y0+side > imgH {
		y0 = imgH - side
	}

	dst := image.NewRGBA(image.Rect(0, 0, faceThumbSize, faceThumbSize))
	scale := side / float64(faceThumbSize)
	minX, minY := bounds.Min.X, bounds.Min.Y
	maxX, maxY := bounds.Max.X-1, bounds.Max.Y-1

	for dy := 0; dy < faceThumbSize; dy++ {
		sy := float64(minY) + y0 + (float64(dy)+0.5)*scale - 0.5
		y1 := int(math.Floor(sy))
		fy := sy - float64(y1)
		y2 := y1 + 1
		if y1 < minY {
			y1 = minY
		}
		if y2 > maxY {
			y2 = maxY
		}
		for dx := 0; dx < faceThumbSize; dx++ {
			sx := float64(minX) + x0 + (float64(dx)+0.5)*scale - 0.5
			x1 := int(math.Floor(sx))
			fx := sx - float64(x1)
			x2 := x1 + 1
			if x1 < minX {
				x1 = minX
			}
			if x2 > maxX {
				x2 = maxX
			}
			r11, g11, b11, _ := src.At(x1, y1).RGBA()
			r21, g21, b21, _ := src.At(x2, y1).RGBA()
			r12, g12, b12, _ := src.At(x1, y2).RGBA()
			r22, g22, b22, _ := src.At(x2, y2).RGBA()

			w11 := (1 - fx) * (1 - fy)
			w21 := fx * (1 - fy)
			w12 := (1 - fx) * fy
			w22 := fx * fy

			r := uint8((float64(r11)*w11 + float64(r21)*w21 + float64(r12)*w12 + float64(r22)*w22) / 257.0)
			g := uint8((float64(g11)*w11 + float64(g21)*w21 + float64(g12)*w12 + float64(g22)*w22) / 257.0)
			b := uint8((float64(b11)*w11 + float64(b21)*w21 + float64(b12)*w12 + float64(b22)*w22) / 257.0)
			dst.SetRGBA(dx, dy, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: faceThumbQuality}); err != nil {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}
