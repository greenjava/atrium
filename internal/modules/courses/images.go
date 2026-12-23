package courses

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// ImageOptions controls derived image dimensions.
type ImageOptions struct {
	MaxDimension       int
	ThumbnailDimension int
}

func (o ImageOptions) withDefaults() ImageOptions {
	if o.MaxDimension <= 0 {
		o.MaxDimension = 1600
	}
	if o.ThumbnailDimension <= 0 {
		o.ThumbnailDimension = 320
	}
	return o
}

type imageVariants struct {
	mimeType    string
	resized     []byte
	resizedMime string
	thumb       []byte
	thumbMime   string
}

func processImage(data []byte, maxDim, thumbDim int) (imageVariants, error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return imageVariants{}, errors.New("invalid or unsupported image")
	}
	mimeType, ok := imageMimeForFormat(format)
	if !ok || !allowedImageMimes[mimeType] {
		return imageVariants{}, errors.New("unsupported image format")
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return imageVariants{}, errors.New("invalid image dimensions")
	}
	out := imageVariants{mimeType: mimeType}
	if width > maxDim || height > maxDim {
		resized := resizeToFit(img, maxDim)
		encoded, mime, err := encodeImage(resized, derivativeMime(mimeType), 85)
		if err != nil {
			return imageVariants{}, err
		}
		out.resized = encoded
		out.resizedMime = mime
	}
	if width > thumbDim || height > thumbDim {
		thumb := resizeToFit(img, thumbDim)
		encoded, mime, err := encodeImage(thumb, derivativeMime(mimeType), 80)
		if err != nil {
			return imageVariants{}, err
		}
		out.thumb = encoded
		out.thumbMime = mime
	}
	return out, nil
}

func imageMimeForFormat(format string) (string, bool) {
	switch format {
	case "jpeg":
		return "image/jpeg", true
	case "png":
		return "image/png", true
	case "gif":
		return "image/gif", true
	case "webp":
		return "image/webp", true
	default:
		return "", false
	}
}

func derivativeMime(sourceMime string) string {
	if sourceMime == "image/jpeg" {
		return "image/jpeg"
	}
	return "image/png"
}

func resizeToFit(src image.Image, max int) image.Image {
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	scale := math.Min(float64(max)/float64(width), float64(max)/float64(height))
	newWidth := maxInt(1, int(math.Round(float64(width)*scale)))
	newHeight := maxInt(1, int(math.Round(float64(height)*scale)))
	dst := image.NewRGBA(image.Rect(0, 0, newWidth, newHeight))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Src, nil)
	return dst
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func encodeImage(img image.Image, mimeType string, quality int) ([]byte, string, error) {
	var buf bytes.Buffer
	if mimeType == "image/jpeg" {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&buf, img); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}

func resizedKey(resourceID string) string { return resourceID + "-resized" }
func thumbKey(resourceID string) string   { return resourceID + "-thumb" }
