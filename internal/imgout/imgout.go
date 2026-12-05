// Package imgout downscales and encodes desktop captures. Shrinking matters:
// a raw 2560x1440 PNG base64-encodes to several megabytes and a single tool
// result can crowd out the agent's whole context window.
package imgout

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
)

// Format identifies an encoding the agent may request.
type Format string

const (
	PNG  Format = "png"
	JPEG Format = "jpeg"
)

// MaxPixels bounds decoded area so a bogus width cannot allocate gigabytes.
const MaxPixels = 40_000_000

// FitWidth returns src unchanged when it already fits maxWidth or when
// maxWidth is zero, otherwise scales down keeping the aspect ratio. Only
// reduction is offered: upscaling a screenshot adds bytes, not information.
func FitWidth(src image.Image, maxWidth int) image.Image {
	if maxWidth <= 0 {
		return src
	}
	b := src.Bounds()
	if b.Dx() <= maxWidth {
		return src
	}
	target := image.Rect(0, 0, maxWidth, b.Dy()*maxWidth/b.Dx())
	if target.Dx()*target.Dy() > MaxPixels {
		target = image.Rect(0, 0, maxWidth, 1)
	}
	dst := image.NewRGBA(target)
	draw.CatmullRom.Scale(dst, target, src, b, draw.Over, nil)
	return dst
}

// Encode serialises an image. JPEG is lossy but typically 5-10x smaller, which
// is the right trade for photographs or when the agent only needs layout.
func Encode(src image.Image, format Format, quality int) ([]byte, error) {
	var buf bytes.Buffer
	switch format {
	case PNG, "":
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, src); err != nil {
			return nil, fmt.Errorf("png encode: %w", err)
		}
	case JPEG:
		if quality <= 0 || quality > 100 {
			quality = 80
		}
		if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: quality}); err != nil {
			return nil, fmt.Errorf("jpeg encode: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported format %q (use png or jpeg)", format)
	}
	return buf.Bytes(), nil
}

// MimeType reports the Content-Type for a format.
func MimeType(format Format) string {
	if format == JPEG {
		return "image/jpeg"
	}
	return "image/png"
}
