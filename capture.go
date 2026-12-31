package pics

import "time"

// Exif holds what is read from a photo. Taken is camera local time stored as UTC, zero when unknown.
type Exif struct {
	Taken       time.Time `json:"taken"`
	Make        string    `json:"make"`
	Model       string    `json:"model"`
	Orientation int       `json:"orientation"`
}

// File is one file of a day directory.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest Digest `json:"digest"`
	Exif   Exif   `json:"exif"`
}

// Capture is one shot with its JPEG and RAW. Files holds the JPEG first, then the rest by name.
type Capture struct {
	Key     string   `json:"key"`
	Files   []File   `json:"files"`
	Rating  Rating   `json:"rating"`
	Tags    []string `json:"tags"`
	Problem string   `json:"problem"` // not "": no rating, tagging or import
}
