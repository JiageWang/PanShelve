package models

type MediaType string

const (
	Movie MediaType = "movie"
	TV    MediaType = "tv"
)

type ChannelType string

const (
	Telegram ChannelType = "telegram"
)

type Channel struct {
	ID        int64       `json:"id"`
	Name      string      `json:"name"`
	Type      ChannelType `json:"type"`
	URL       string      `json:"url"`
	Enabled   bool        `json:"enabled"`
	LastFetch *string     `json:"lastFetchAt"`
	Cursor    *string     `json:"cursor"`
	Error     *string     `json:"error"`
	CreatedAt string      `json:"createdAt"`
}

type MediaTags struct {
	Resolution string `json:"resolution,omitempty"`
	Source     string `json:"source,omitempty"`
	Codec      string `json:"codec,omitempty"`
	Audio      string `json:"audio,omitempty"`
	HDR        string `json:"hdr,omitempty"`
	Language   string `json:"language,omitempty"`
	Season     int    `json:"season,omitempty"`
	Episode    int    `json:"episode,omitempty"`
	SeasonText string `json:"seasonText,omitempty"`
	SizeText   string `json:"sizeText,omitempty"`
	ParsedSize int64  `json:"parsedSizeBytes,omitempty"`
}

type Resource struct {
	ID          int64     `json:"id,omitempty"`
	Title       string    `json:"title"`
	RawTitle    string    `json:"rawTitle"`
	MediaType   MediaType `json:"mediaType"`
	Year        int       `json:"year,omitempty"`
	DriveType   string    `json:"driveType"`
	ShareURL    string    `json:"shareUrl"`
	ShareCode   string    `json:"shareCode"`
	Passcode    string    `json:"passcode,omitempty"`
	Stoken      string    `json:"stoken,omitempty"`
	SizeBytes   int64     `json:"sizeBytes"`
	ChannelID   *int64    `json:"channelId,omitempty"`
	PublishedAt *string   `json:"publishedAt,omitempty"`
	Fingerprint string    `json:"fingerprint"`
	Score       int       `json:"score"`
	Tags        MediaTags `json:"tags"`
	CreatedAt   string    `json:"createdAt,omitempty"`
}

type FeedItem struct {
	Title       string
	Text        string
	URL         string
	PublishedAt string
}
