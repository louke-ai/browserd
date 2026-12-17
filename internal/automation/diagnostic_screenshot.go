package automation

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
)

// Keep diagnostic screenshots small because the HTTP tool result includes the
// diagnostics twice (inside run_result and in the top-level diagnostics field).
// This leaves ample room under the kernel's 4 MiB response limit for traces and
// other output fields.
const maxDiagnosticScreenshotBase64Bytes = 1 << 20

const maxDiagnosticScreenshotSourceBytes = 16 << 20

type diagnosticScreenshot struct {
	base64        string
	mimeType      string
	omittedReason string
}

func boundDiagnosticScreenshot(encoded string) diagnosticScreenshot {
	if encoded == "" {
		return diagnosticScreenshot{}
	}
	if len(encoded) <= maxDiagnosticScreenshotBase64Bytes {
		mime := "image/png"
		if len(encoded) >= 4 && encoded[:4] == "/9j/" {
			mime = "image/jpeg"
		}
		return diagnosticScreenshot{base64: encoded, mimeType: mime}
	}

	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) > maxDiagnosticScreenshotSourceBytes {
		return diagnosticScreenshot{omittedReason: "screenshot exceeded the diagnostic size budget"}
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 32_000_000 {
		return diagnosticScreenshot{omittedReason: "screenshot could not be safely compressed"}
	}
	source, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return diagnosticScreenshot{omittedReason: "screenshot could not be compressed"}
	}

	// Reduce dimensions progressively, then lower JPEG quality. Every attempt is
	// checked against the encoded payload budget; unusually complex images are
	// omitted instead of making the whole browser tool response fail.
	for _, maxDimension := range []int{1600, 1200, 900, 640, 480, 320} {
		candidate := resizeDiagnosticImage(source, maxDimension)
		for _, quality := range []int{78, 62, 46, 32} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, candidate, &jpeg.Options{Quality: quality}); err != nil {
				continue
			}
			encodedJPEG := base64.StdEncoding.EncodeToString(buf.Bytes())
			if len(encodedJPEG) <= maxDiagnosticScreenshotBase64Bytes {
				return diagnosticScreenshot{base64: encodedJPEG, mimeType: "image/jpeg"}
			}
		}
	}
	return diagnosticScreenshot{omittedReason: "screenshot exceeded the diagnostic size budget after compression"}
}

func resizeDiagnosticImage(source image.Image, maxDimension int) image.Image {
	bounds := source.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= maxDimension && h <= maxDimension {
		return source
	}
	scale := float64(maxDimension) / float64(max(w, h))
	dstW := max(1, int(float64(w)*scale))
	dstH := max(1, int(float64(h)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sourceY := bounds.Min.Y + min(h-1, int(float64(y)/scale))
		for x := 0; x < dstW; x++ {
			sourceX := bounds.Min.X + min(w-1, int(float64(x)/scale))
			dst.Set(x, y, color.RGBAModel.Convert(source.At(sourceX, sourceY)))
		}
	}
	return dst
}
