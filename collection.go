package pics

// Collection is a named set of day directories.
type Collection struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// CollectionInfo is a collection with its date range and counts.
type CollectionInfo struct {
	Collection
	First    string `json:"first"`
	Last     string `json:"last"`
	Days     int    `json:"days"`
	Captures int    `json:"captures"`
	Unrated  int    `json:"unrated"`
}

// DayInfo is a day in a listing.
type DayInfo struct {
	Path     string   `json:"path"`
	Date     string   `json:"date"`
	Title    string   `json:"title"`
	Captures int      `json:"captures"`
	Unrated  int      `json:"unrated"`
	Others   int      `json:"others"`
	Problems []string `json:"problems"`
}

// TagCount is a tag with the number of captures that have it.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// Query selects captures. "" and nil mean any; a pointer to Unrated means unrated only.
type Query struct {
	Collection, Tag string
	Rating          *Rating
	Limit, Offset   int
}

// Hit is a capture found by a Query.
type Hit struct {
	Day     string  `json:"day"`
	Capture Capture `json:"capture"`
}
