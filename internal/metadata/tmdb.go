package metadata

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

// tmdbBaseURL 指向 TMDB v3 API 根地址，支持 TMDB_BASE_URL 环境变量指向镜像/代理，
// 也可在测试中替换为本地桩服务。
var tmdbBaseURL = defaultTMDBBaseURL()

func defaultTMDBBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("TMDB_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.themoviedb.org/3"
}

// SetTMDBBaseURL 仅供测试注入桩服务，传空恢复官方地址。
func SetTMDBBaseURL(base string) {
	if strings.TrimSpace(base) == "" {
		tmdbBaseURL = "https://api.themoviedb.org/3"
	} else {
		tmdbBaseURL = strings.TrimRight(base, "/")
	}
}

type TmdbMedia struct {
	ID           int     `json:"id"`
	Title        string  `json:"title"`
	OriginalName string  `json:"originalName"`
	Overview     string  `json:"overview"`
	ReleaseDate  string  `json:"releaseDate"`
	Year         int     `json:"year"`
	PosterPath   string  `json:"posterPath"`
	VoteAverage  float64 `json:"voteAverage"`
	Type         string  `json:"type"`
}

// TmdbEpisode 描述 TMDB 中一季内的单集元信息。
type TmdbEpisode struct {
	EpisodeNumber int    `json:"episodeNumber"`
	Name          string `json:"name"`
	AirDate       string `json:"airDate"`
	Overview      string `json:"overview"`
}

// TmdbSeason 描述 TMDB 中的一季元信息，用于媒体库剧集三层目录（剧 → 季 → 集）展示。
type TmdbSeason struct {
	SeasonNumber int           `json:"seasonNumber"`
	Name         string        `json:"name"`
	Overview     string        `json:"overview"`
	PosterPath   string        `json:"posterPath"`
	AirDate      string        `json:"airDate"`
	EpisodeCount int           `json:"episodeCount"`
	Episodes     []TmdbEpisode `json:"episodes,omitempty"`
}

var (
	tmdbCacheMu sync.RWMutex
	tmdbCache   = map[string]cacheEntry{}
)

type cacheEntry struct {
	at    time.Time
	value json.RawMessage
}

func tmdbGet(endpoint string, params url.Values, dst any) error {
	cfg := db.GetSettings().TMDB
	if cfg.APIKey == "" {
		return fmt.Errorf("未配置 TMDB API Key")
	}
	q := url.Values{}
	for k, v := range params {
		q[k] = v
	}
	q.Set("api_key", cfg.APIKey)
	if cfg.Language != "" {
		q.Set("language", cfg.Language)
	}
	if cfg.Region != "" {
		q.Set("region", cfg.Region)
	}
	target := tmdbBaseURL + endpoint + "?" + q.Encode()
	tmdbCacheMu.RLock()
	hit, ok := tmdbCache[target]
	tmdbCacheMu.RUnlock()
	if ok && time.Since(hit.at) < 24*time.Hour {
		return json.Unmarshal(hit.value, dst)
	}
	res, err := core.DoRequestProxied("GET", target, nil, nil, 15*time.Second)
	if err != nil {
		return err
	}
	if res.Status >= 400 {
		return fmt.Errorf("TMDB HTTP %d: %s", res.Status, res.Text()[:min(200, len(res.Text()))])
	}
	tmdbCacheMu.Lock()
	tmdbCache[target] = cacheEntry{at: time.Now(), value: append(json.RawMessage(nil), res.RawBody...)}
	tmdbCacheMu.Unlock()
	return json.Unmarshal(res.RawBody, dst)
}

func SearchTmdb(title, typ string, year int) *TmdbMedia {
	if db.GetSettings().TMDB.APIKey == "" {
		return nil
	}
	q := url.Values{"query": {title}}
	if year > 0 {
		q.Set("year", fmt.Sprintf("%d", year))
	}
	var resp struct {
		Results []struct {
			ID            int     `json:"id"`
			Title         string  `json:"title"`
			Name          string  `json:"name"`
			OriginalTitle string  `json:"original_title"`
			OriginalName  string  `json:"original_name"`
			Overview      string  `json:"overview"`
			ReleaseDate   string  `json:"release_date"`
			FirstAirDate  string  `json:"first_air_date"`
			PosterPath    string  `json:"poster_path"`
			VoteAverage   float64 `json:"vote_average"`
		} `json:"results"`
	}
	if err := tmdbGet("/search/"+typ, q, &resp); err != nil {
		return nil
	}
	qNorm := normalizeTmdbTitle(title)
	var best *TmdbMedia
	bestScore := -1.0
	for i := range resp.Results {
		r := resp.Results[i]
		date := r.ReleaseDate
		if date == "" {
			date = r.FirstAirDate
		}
		y := 0
		if len(date) >= 4 {
			fmt.Sscanf(date[:4], "%d", &y)
		}
		t := firstNonEmpty(r.Title, r.Name)
		orig := firstNonEmpty(r.OriginalTitle, r.OriginalName)
		// 保持风格统一：只接受标题与查询词确实相符的结果，避免 TMDB 返回无关首条
		sim := tmdbTitleSimilarity(qNorm, t, orig)
		if sim < 0.5 {
			continue
		}
		m := &TmdbMedia{
			ID: r.ID, Title: t, OriginalName: orig,
			Overview: r.Overview, ReleaseDate: date, Year: y,
			PosterPath: r.PosterPath, VoteAverage: r.VoteAverage, Type: typ,
		}
		score := sim*10 + r.VoteAverage/10
		if year > 0 && y == year {
			score += 5
		}
		if score > bestScore {
			bestScore, best = score, m
		}
	}
	return best
}

// SearchTmdbCandidates 返回 TMDB 搜索候选，供用户手动输入标题后自行确认。
// 相比 SearchTmdb 的严格自动匹配，这里不做相似度淘汰，由用户从候选中选定权威作品。
func SearchTmdbCandidates(title, typ string, year int) []TmdbMedia {
	if typ != "movie" && typ != "tv" {
		return nil
	}
	title = strings.TrimSpace(title)
	if title == "" || db.GetSettings().TMDB.APIKey == "" {
		return nil
	}
	q := url.Values{"query": {title}}
	if year > 0 {
		q.Set("year", fmt.Sprintf("%d", year))
	}
	var resp struct {
		Results []struct {
			ID            int     `json:"id"`
			Title         string  `json:"title"`
			Name          string  `json:"name"`
			OriginalTitle string  `json:"original_title"`
			OriginalName  string  `json:"original_name"`
			Overview      string  `json:"overview"`
			ReleaseDate   string  `json:"release_date"`
			FirstAirDate  string  `json:"first_air_date"`
			PosterPath    string  `json:"poster_path"`
			VoteAverage   float64 `json:"vote_average"`
		} `json:"results"`
	}
	if err := tmdbGet("/search/"+typ, q, &resp); err != nil {
		return nil
	}
	qNorm := normalizeTmdbTitle(title)
	out := make([]TmdbMedia, 0, len(resp.Results))
	for _, r := range resp.Results {
		date := r.ReleaseDate
		if date == "" {
			date = r.FirstAirDate
		}
		y := 0
		if len(date) >= 4 {
			fmt.Sscanf(date[:4], "%d", &y)
		}
		out = append(out, TmdbMedia{
			ID: r.ID, Title: firstNonEmpty(r.Title, r.Name),
			OriginalName: firstNonEmpty(r.OriginalTitle, r.OriginalName),
			Overview:     r.Overview, ReleaseDate: date, Year: y,
			PosterPath: r.PosterPath, VoteAverage: r.VoteAverage, Type: typ,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		si := tmdbTitleSimilarity(qNorm, out[i].Title, out[i].OriginalName)*10 + out[i].VoteAverage/10
		sj := tmdbTitleSimilarity(qNorm, out[j].Title, out[j].OriginalName)*10 + out[j].VoteAverage/10
		if year > 0 {
			if out[i].Year == year {
				si += 5
			}
			if out[j].Year == year {
				sj += 5
			}
		}
		return si > sj
	})
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

func normalizeTmdbTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func tmdbTitleSimilarity(qNorm, title, original string) float64 {
	if qNorm == "" {
		return 0
	}
	cands := []string{normalizeTmdbTitle(title), normalizeTmdbTitle(original)}
	best := 0.0
	for _, c := range cands {
		if c == "" {
			continue
		}
		if c == qNorm {
			return 1
		}
		if strings.Contains(c, qNorm) || strings.Contains(qNorm, c) {
			short, long := len([]rune(c)), len([]rune(qNorm))
			if short > long {
				short, long = long, short
			}
			v := float64(short) / float64(long)
			if v > best {
				best = v
			}
		} else {
			// 二元组重合度，容忍中英文混合或轻微差异
			qb := bigrams(qNorm)
			cb := bigrams(c)
			if len(qb) > 0 && len(cb) > 0 {
				hit := 0
				for g := range qb {
					if cb[g] {
						hit++
					}
				}
				v := float64(hit) / float64(len(qb)) * 0.85
				if v > best {
					best = v
				}
			}
		}
	}
	return best
}

func bigrams(s string) map[string]bool {
	rs := []rune(s)
	out := map[string]bool{}
	for i := 0; i+1 < len(rs); i++ {
		out[string(rs[i:i+2])] = true
	}
	if len(rs) == 1 {
		out[string(rs)] = true
	}
	return out
}

func GetTmdbByID(id int, typ string) *TmdbMedia {
	if db.GetSettings().TMDB.APIKey == "" {
		return nil
	}
	var raw struct {
		ID            int     `json:"id"`
		Title         string  `json:"title"`
		Name          string  `json:"name"`
		OriginalTitle string  `json:"original_title"`
		OriginalName  string  `json:"original_name"`
		Overview      string  `json:"overview"`
		ReleaseDate   string  `json:"release_date"`
		FirstAirDate  string  `json:"first_air_date"`
		PosterPath    string  `json:"poster_path"`
		VoteAverage   float64 `json:"vote_average"`
	}
	if err := tmdbGet(fmt.Sprintf("/%s/%d", typ, id), nil, &raw); err != nil {
		return nil
	}
	date := firstNonEmpty(raw.ReleaseDate, raw.FirstAirDate)
	y := 0
	if len(date) >= 4 {
		fmt.Sscanf(date[:4], "%d", &y)
	}
	return &TmdbMedia{
		ID: raw.ID, Title: firstNonEmpty(raw.Title, raw.Name),
		OriginalName: firstNonEmpty(raw.OriginalTitle, raw.OriginalName),
		Overview:     raw.Overview, ReleaseDate: date, Year: y,
		PosterPath: raw.PosterPath, VoteAverage: raw.VoteAverage, Type: typ,
	}
}

// GetTmdbSeason 从 TMDB 拉取指定剧集的某一季元信息（季名、海报、集数、首播日期）。
func GetTmdbSeason(tvID, season int) *TmdbSeason {
	if tvID <= 0 || season < 0 || db.GetSettings().TMDB.APIKey == "" {
		return nil
	}
	var resp struct {
		SeasonNumber int    `json:"season_number"`
		Name         string `json:"name"`
		Overview     string `json:"overview"`
		PosterPath   string `json:"poster_path"`
		AirDate      string `json:"air_date"`
		Episodes     []struct {
			EpisodeNumber int    `json:"episode_number"`
			Name          string `json:"name"`
			AirDate       string `json:"air_date"`
			Overview      string `json:"overview"`
		} `json:"episodes"`
	}
	if err := tmdbGet(fmt.Sprintf("/tv/%d/season/%d", tvID, season), nil, &resp); err != nil {
		return nil
	}
	eps := make([]TmdbEpisode, 0, len(resp.Episodes))
	for _, e := range resp.Episodes {
		eps = append(eps, TmdbEpisode{
			EpisodeNumber: e.EpisodeNumber, Name: e.Name, AirDate: e.AirDate, Overview: e.Overview,
		})
	}
	return &TmdbSeason{
		SeasonNumber: resp.SeasonNumber, Name: resp.Name, Overview: resp.Overview,
		PosterPath: resp.PosterPath, AirDate: resp.AirDate, EpisodeCount: len(resp.Episodes),
		Episodes: eps,
	}
}

// GetSeasonEpisodeName 从 TMDB 拉取指定剧集某一季某一集的官方集名。
func GetSeasonEpisodeName(tvID, season, episode int) string {
	var resp struct {
		Episodes []struct {
			EpisodeNumber int    `json:"episode_number"`
			Name          string `json:"name"`
		} `json:"episodes"`
	}
	if err := tmdbGet(fmt.Sprintf("/tv/%d/season/%d", tvID, season), nil, &resp); err != nil {
		return ""
	}
	for _, e := range resp.Episodes {
		if e.EpisodeNumber == episode {
			return e.Name
		}
	}
	return ""
}

func PosterURL(p string, size string) string {
	if p == "" {
		return ""
	}
	return "https://image.tmdb.org/t/p/" + size + p
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
