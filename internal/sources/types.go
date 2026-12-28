package sources

import "panshelve/internal/models"

type MediaType = models.MediaType

const (
	Movie = models.Movie
	TV    = models.TV
)

type ChannelType = models.ChannelType

const (
	Telegram = models.Telegram
)

type Channel = models.Channel
type MediaTags = models.MediaTags
type Resource = models.Resource
type FeedItem = models.FeedItem
