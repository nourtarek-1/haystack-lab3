package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // register JPEG for image.Decode
	_ "image/png"  // register PNG for image.Decode

	"github.com/gen2brain/webp"
	"golang.org/x/image/draw"
)

const (
	thumbMaxSide = 160  // longest side of the thumbnail, in pixels
	fullMaxSide  = 2048 // cap for the full size, so huge uploads don't fill the store
	thumbQuality = 75   // WebP quality 0-100
	fullQuality  = 85
)

var errNotImage = errors.New("upload is not a PNG or JPEG image")

// variants holds the two encoded sizes of one photo.
type variants struct {
	thumb []byte
	full  []byte
}

// makeVariants decodes the upload once and encodes a WebP thumbnail and a
// WebP full size. The frontend does this before asking the directory for an
// id, so a bad upload never reserves one.
func makeVariants(data []byte) (variants, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return variants{}, errNotImage
	}

	full, err := encodeWebP(scaleToFit(src, fullMaxSide), fullQuality)
	if err != nil {
		return variants{}, fmt.Errorf("encode full: %w", err)
	}
	thumb, err := encodeWebP(scaleToFit(src, thumbMaxSide), thumbQuality)
	if err != nil {
		return variants{}, fmt.Errorf("encode thumb: %w", err)
	}
	return variants{thumb: thumb, full: full}, nil
}

// scaleToFit shrinks img so its longest side is at most maxSide, keeping the
// aspect ratio. Images that already fit are returned unchanged.
func scaleToFit(img image.Image, maxSide int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxSide && h <= maxSide {
		return img
	}
	if w >= h {
		h = max(1, h*maxSide/w)
		w = maxSide
	} else {
		w = max(1, w*maxSide/h)
		h = maxSide
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

func encodeWebP(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
