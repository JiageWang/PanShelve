package sources

import (
	"panshelve/internal/drives"
	"panshelve/internal/matching"
)

type BuildParams struct {
	RawTitle   string
	SizeBytes  int64
	DriveType  drives.DriveType
	ShareURL   string
	ShareCode  string
	Passcode   string
	ChannelID  *int64
	Published  *string
	QueryTitle string
	QueryType  MediaType
	QueryYear  int
}

func BuildResource(params BuildParams) *Resource {
	ev := matching.ScoreResource(params.RawTitle, params.QueryTitle, params.QueryType, params.QueryYear)
	if ev.Rejected {
		return nil
	}
	typ := params.QueryType
	if typ == "" {
		typ = ev.Parsed.Type
	}
	size := params.SizeBytes
	if size == 0 {
		size = ev.Parsed.Tags.ParsedSize
	}
	return &Resource{
		Title: ev.Parsed.CleanTitle, RawTitle: params.RawTitle, MediaType: typ, Year: ev.Parsed.Year,
		DriveType: string(params.DriveType), ShareURL: params.ShareURL, ShareCode: params.ShareCode,
		Passcode: params.Passcode, SizeBytes: size, ChannelID: params.ChannelID, PublishedAt: params.Published,
		Fingerprint: FingerprintOf(params.DriveType, params.ShareCode, params.RawTitle),
		Score:       ev.Score, Tags: ev.Parsed.Tags,
	}
}
