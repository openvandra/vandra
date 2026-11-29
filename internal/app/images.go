package app

import (
	"bytes"
	"image"
	_ "image/gif" // for DecodeConfig
	_ "image/jpeg"
	_ "image/png"
	"net/http"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// imagePrefix starts the names of image blobs.
	imagePrefix = "image/"
	// maxImages bounds the images of one item.
	maxImages = 32
)

// pictures are the media types an image may be. Others, such as SVG, can
// carry scripts.
var pictures = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// images returns the images of it.
func images(it *apppb.Item) []*apppb.Image {
	if u := it.GetUser(); u != nil {
		return u.GetImages()
	}
	return it.GetToolResult().GetImages()
}

// setImages replaces the images of it, which has some.
func setImages(it *apppb.Item, ims []*apppb.Image) {
	if u := it.GetUser(); u != nil {
		u.Images = ims
		return
	}
	it.GetToolResult().Images = ims
}

// nameImages readies it's images for clients: it drops those that are not
// pictures, describes the rest, names the bytes of each kept one blob(n)
// for its index n among the agent's images, and lets go of the bytes.
// keep, if not nil, is given the bytes of each named image and may refuse
// them. An image without bytes was described already, by an agent's plugin.
func nameImages(it *apppb.Item, blob func(n int) string, keep func(name string, data []byte) bool) {
	ims := images(it)
	if len(ims) == 0 {
		return
	}
	var kept []*apppb.Image
	for n, im := range ims {
		if len(kept) == maxImages {
			break
		}
		data := describe(im)
		if !pictures[im.GetMediaType()] {
			continue
		}
		out := &apppb.Image{MediaType: im.GetMediaType(), Size: im.GetSize(), Width: im.GetWidth(), Height: im.GetHeight(), At: im.GetAt()}
		if name := blob(n); name != "" && len(name) <= maxBlobName && (keep == nil || data != nil && keep(name, data)) {
			out.Blob = name
		}
		kept = append(kept, out)
	}
	setImages(it, kept)
}

// DescribeImages describes the images of items in place, as nameImages
// would, and lets go of their bytes: a plugin answers a read so, and the
// Node reads the bytes of one only when it is asked for. An image whose
// bytes are not a picture is left with no media type.
func DescribeImages(items []*apppb.Item) {
	for _, it := range items {
		for _, im := range images(it) {
			describe(im)
		}
	}
}

// describe sets im's media type, size and shape as its bytes say, lets go
// of them and returns them; nil, for an image described already.
func describe(im *apppb.Image) []byte {
	data := im.GetData()
	if data == nil {
		return nil
	}
	im.MediaType, im.Size, im.Width, im.Height, im.Data = picture(data), uint64(len(data)), 0, 0, nil
	if im.MediaType == "" {
		return data
	}
	if c, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && c.Width > 0 && c.Height > 0 {
		im.Width, im.Height = uint32(min(c.Width, 1<<30)), uint32(min(c.Height, 1<<30))
	}
	return data
}

// maxBlobName is the protocol's bound on a name.
const maxBlobName = 256

// picture returns the media type of data, or "" if it is not a picture.
func picture(data []byte) string {
	if t := http.DetectContentType(data); pictures[t] {
		return t
	}
	return ""
}
