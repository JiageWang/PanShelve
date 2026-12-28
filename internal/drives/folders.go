package drives

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

// 当前默认媒体根目录：电影 /PanShelve/movies、剧集 /PanShelve/tv、暂存 /PanShelve/temp；
// 可在「系统设置」自定义，媒体库扫描与转存归位共用同一份配置。
// LegacyHubRootName 仅用于识别历史 /CloudMediaHub 目录族。
const (
	HubRootName       = "PanShelve"
	LegacyHubRootName = "CloudMediaHub"
	FolderMovie       = "movies"
	FolderTV          = "tv"
	FolderTemp        = "temp" // 转存先落此目录，重命名归位后再移走
)

// IsHubRoot 判断目录名是否为当前或历史默认根目录名。
func IsHubRoot(name string) bool {
	return strings.EqualFold(name, HubRootName) || strings.EqualFold(name, LegacyHubRootName)
}

// FirstSegment 返回以 "/" 开头的网盘路径的首段目录名。
func FirstSegment(relPath string) string {
	clean := db.CleanPathRoot(relPath)
	if clean == "" {
		return ""
	}
	return strings.Split(strings.Trim(clean, "/"), "/")[0]
}

// EnsureFolderPath 按 "/A/B/C" 逐级查找或创建网盘目录，返回末级目录 ID/路径。
func EnsureFolderPath(t DriveType, relPath string, creds Credentials) (string, error) {
	clean := db.CleanPathRoot(relPath)
	if clean == "" {
		return "", errors.New("网盘目录路径无效")
	}
	parent := RootID(t)
	var last string
	for _, seg := range strings.Split(strings.Trim(clean, "/"), "/") {
		id, err := EnsureFolderIn(t, seg, parent, creds)
		if err != nil {
			return "", fmt.Errorf("创建目录 %s 失败: %w", clean, err)
		}
		parent, last = id, id
	}
	return last, nil
}

// RootNameFor 返回账号实际使用的顶层目录名（用于展示与旧路径识别）。
func RootNameFor(folders HubFolders) string {
	if name := FirstSegment(folders.MovieRoot); name != "" {
		return name
	}
	if folders.RootName != "" {
		return folders.RootName
	}
	if folders.Root != "" {
		return LegacyHubRootName
	}
	return HubRootName
}

// RootName 返回指定账号网盘内实际使用的顶层目录名（只读本地映射，不发起网络请求）。
func RootName(accountID int64) string {
	return RootNameFor(GetHubFolders(accountID))
}

// RootID 返回各网盘根目录标识（用于创建顶层文件夹）。
func RootID(t DriveType) string {
	switch t {
	case Quark, Pan115:
		return "0"
	case Baidu:
		return "/"
	case Aliyun:
		return "root"
	default:
		return ""
	}
}

// EnsureFolderIn 在 parentID 下查找或创建名为 name 的文件夹，返回文件夹 ID/路径。
// 幂等：已存在同名目录时直接返回，不重复创建。
func EnsureFolderIn(t DriveType, name, parentID string, creds Credentials) (string, error) {
	adapter, ok := adapters[t]
	if !ok {
		return "", errors.New("不支持的网盘类型: " + string(t))
	}
	if parentID == "" {
		parentID = RootID(t)
	}
	// 先在目标目录下查找同名文件夹
	files, err := adapter.ListFiles(parentID, creds)
	if err == nil {
		for _, f := range files {
			if f.IsDir && strings.EqualFold(f.Name, name) {
				return f.ID, nil
			}
		}
	}
	return createFolder(t, name, parentID, creds)
}

func createFolder(t DriveType, name, parentID string, creds Credentials) (string, error) {
	switch t {
	case Quark:
		a := &quarkAdapter{}
		data, err := a.call("POST", "/file?pr=ucpro&fr=pc", nil, map[string]any{
			"pdir_fid": parentID, "file_name": name, "dir_path": "", "dir_init_lock": false,
		}, creds, "", 0)
		if err != nil {
			return "", err
		}
		id := asStr(data["fid"])
		if id == "" {
			return "", &DriveError{Msg: "夸克创建文件夹未返回 fid", Drive: Quark}
		}
		return id, nil
	case Aliyun:
		a := &aliyunAdapter{}
		driveID := creds["driveId"]
		if driveID == "" {
			if u, err := a.call("/v2/user/get", map[string]any{}, creds, "", 12*time.Second); err == nil {
				driveID = firstNonEmpty(asStr(u["default_drive_id"]), asStr(u["defaultDriveId"]), asStr(u["drive_id"]))
			}
		}
		res, err := a.call("/adrive/v2/file/createWithFolders", map[string]any{
			"drive_id": driveID, "parent_file_id": parentID,
			"name": name, "type": "folder",
		}, creds, "", 0)
		if err != nil {
			return "", err
		}
		id := asStr(res["file_id"])
		if id == "" {
			return "", &DriveError{Msg: "阿里云盘创建文件夹未返回 file_id", Drive: Aliyun}
		}
		return id, nil
	case Baidu:
		a := &baiduAdapter{}
		path := strings.TrimSuffix(parentID, "/") + "/" + name
		bd := creds["bdstoken"]
		if bd == "" {
			ids, err := a.bdstoken(creds)
			if err == nil {
				bd = ids
			}
		}
		target := baiduAPI + "/rest/2.0/xpan/file?method=create&app_id=" + baiduAppID + "&bdstoken=" + bd
		v := url.Values{"path": {path}, "isdir": {"1"}, "rtype": {"0"}}
		res, derr := PostForm(target, v, a.headers(creds))
		if derr != nil {
			return "", derr
		}
		m, err := decodeResp(res)
		if err != nil {
			return "", err
		}
		if err := errOf(m, Baidu); err != nil {
			return "", err
		}
		return firstNonEmpty(asStr(m["path"]), path), nil
	case Pan115:
		a := &pan115Adapter{}
		// 115 /files/add 的 cid/cname 在响应顶层（不在 data 下），且只需 pid+cname。
		res, err := PostForm("https://webapi.115.com/files/add", url.Values{
			"pid": {parentID}, "cname": {name},
		}, a.headers(creds))
		if err != nil {
			return "", err
		}
		m, derr := decodeResp(res)
		if derr != nil {
			return "", derr
		}
		if err := errOf(m, Pan115); err != nil {
			return "", err
		}
		id := pan115FolderID(m)
		if id == "" {
			return "", &DriveError{Msg: "115 创建文件夹未返回 cid", Drive: Pan115}
		}
		return id, nil
	default:
		return "", errors.New("不支持的网盘类型: " + string(t))
	}
}

// pan115FolderID 兼容 115 /files/add 顶层 cid（新版）与 data.cid（旧版）响应。
func pan115FolderID(m map[string]any) string {
	data := asMap(m["data"])
	return asStr(firstNonEmpty(
		asStr(m["cid"]), asStr(m["file_id"]),
		asStr(data["cid"]), asStr(data["fid"]),
	))
}

// HubFolders 记录某个网盘账号内电影/剧集/暂存目录的 ID 与已生效的配置路径。
// MovieRoot/TVRoot/TempRoot 为空的历史记录按默认路径 /{movies,tv,temp} 解释。
type HubFolders struct {
	Root      string `json:"root"`
	RootName  string `json:"rootName,omitempty"`
	MovieRoot string `json:"movieRoot,omitempty"`
	TVRoot    string `json:"tvRoot,omitempty"`
	TempRoot  string `json:"tempRoot,omitempty"`
	Movie     string `json:"movie"`
	TV        string `json:"tv"`
	Temp      string `json:"temp"`
}

// Valid 判断目录映射是否完整。
func (h HubFolders) Valid() bool {
	return h.Root != "" && h.Movie != "" && h.TV != "" && h.Temp != ""
}

// ConfiguredPaths 返回该账号目录映射实际对应的媒体根目录配置（兼容旧记录）。
func (h HubFolders) ConfiguredPaths() db.PathsConfig {
	p := db.DefaultPaths()
	if h.MovieRoot != "" {
		p.MovieRoot = h.MovieRoot
	}
	if h.TVRoot != "" {
		p.TVRoot = h.TVRoot
	}
	return p.Normalize()
}

// ConfiguredTempRoot 返回该账号实际对应的暂存根目录。
func (h HubFolders) ConfiguredTempRoot() string {
	if h.TempRoot != "" {
		if clean := db.CleanPathRoot(h.TempRoot); clean != "" {
			return clean
		}
	}
	return h.ConfiguredPaths().TempRoot()
}

// MatchesSettings 判断已缓存目录映射是否与当前设置中的媒体根目录一致。
func (h HubFolders) MatchesSettings() bool {
	want := db.GetSettings().Paths.Normalize()
	if h.RootName != "" && !strings.EqualFold(h.RootName, FirstSegment(want.MovieRoot)) {
		return false
	}
	// 只比对网盘根目录；本地映射目录不影响网盘目录映射缓存
	configured := h.ConfiguredPaths()
	return configured.MovieRoot == want.MovieRoot && configured.TVRoot == want.TVRoot &&
		h.ConfiguredTempRoot() == want.TempRoot()
}

// CategoryRoot 返回不带前导 "/" 的电影或剧集根目录相对路径（用于展示与拼接完整路径）。
func (h HubFolders) CategoryRoot(category string) string {
	p := h.ConfiguredPaths()
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "movie", FolderMovie:
		return strings.Trim(p.MovieRoot, "/")
	case FolderTV:
		return strings.Trim(p.TVRoot, "/")
	default:
		return strings.Trim(h.ConfiguredTempRoot(), "/")
	}
}

// CategoryRootForAccount 读取账号目录映射并给出对应媒体类型的根目录相对路径。
func CategoryRootForAccount(accountID int64, category string) string {
	return GetHubFolders(accountID).CategoryRoot(category)
}

// TempPathFor 返回不带前导 "/" 的暂存目录相对路径。
func TempPathFor(folders HubFolders) string {
	return strings.Trim(folders.ConfiguredTempRoot(), "/")
}

// IsKnownRootSegment 判断路径首段是否属于账号当前配置或历史默认根目录。
func IsKnownRootSegment(name string, folders HubFolders) bool {
	if IsHubRoot(name) {
		return true
	}
	for _, p := range []string{
		folders.MovieRoot, folders.TVRoot, folders.TempRoot,
		db.GetSettings().Paths.MovieRoot, db.GetSettings().Paths.TVRoot,
	} {
		if strings.EqualFold(name, FirstSegment(p)) {
			return true
		}
	}
	return false
}

// StripCategoryRoot 从网盘相对路径中识别并剥离电影/剧集媒体根目录，
// 返回 ("movie"/"tv", 剩余路径段, true)。按最长前缀优先匹配当前配置、
// 系统默认与历史默认路径，使媒体库扫描、转存归位与删除在任意根目录下保持一致。
func StripCategoryRoot(relPath string, folders HubFolders) (string, []string, bool) {
	clean := db.CleanPathRoot(relPath)
	if clean == "" {
		return "", nil, false
	}
	segs := strings.Split(strings.Trim(clean, "/"), "/")
	type candidate struct {
		prefix   []string
		category string
	}
	var candidates []candidate
	add := func(root, category string) {
		c := db.CleanPathRoot(root)
		if c == "" {
			return
		}
		candidates = append(candidates, candidate{
			prefix:   strings.Split(strings.Trim(c, "/"), "/"),
			category: category,
		})
	}
	current := db.GetSettings().Paths.Normalize()
	configured := folders.ConfiguredPaths()
	add(configured.MovieRoot, "movie")
	add(configured.TVRoot, "tv")
	add(current.MovieRoot, "movie")
	add(current.TVRoot, "tv")
	add(db.DefaultMovieRoot, "movie")
	add(db.DefaultTVRoot, "tv")
	add(db.LegacyDefaultMovieRoot, "movie")
	add(db.LegacyDefaultTVRoot, "tv")
	add(db.PrevDefaultMovieRoot, "movie")
	add(db.PrevDefaultTVRoot, "tv")
	add("/"+LegacyHubRootName+"/"+FolderMovie, "movie")
	add("/"+LegacyHubRootName+"/"+FolderTV, "tv")
	add("/"+HubRootName, "")
	add("/"+LegacyHubRootName, "")

	sort.SliceStable(candidates, func(i, j int) bool {
		return len(candidates[i].prefix) > len(candidates[j].prefix)
	})
	for _, c := range candidates {
		if len(segs) <= len(c.prefix) {
			continue
		}
		match := true
		for i, seg := range c.prefix {
			if !strings.EqualFold(seg, segs[i]) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if c.category != "" {
			return c.category, segs[len(c.prefix):], true
		}
		switch strings.ToLower(segs[len(c.prefix)]) {
		case FolderMovie:
			return "movie", segs[len(c.prefix)+1:], true
		case FolderTV:
			return "tv", segs[len(c.prefix)+1:], true
		}
	}
	return "", nil, false
}

// FolderForMedia 按媒体类型返回对应分类目录，未匹配时返回根目录。
func (h HubFolders) FolderForMedia(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "movie":
		return h.Movie
	case "tv":
		return h.TV
	default:
		return h.Root
	}
}

// EnsureHubFolders 幂等创建设置中的电影/剧集根目录与暂存目录，并持久化到账号 extra_json。
// 当用户在系统设置中修改根目录后，再次调用会自动为新路径建立目录映射。
func EnsureHubFolders(accountID int64) (HubFolders, error) {
	a, err := GetAccount(accountID, true)
	if err != nil {
		return HubFolders{}, err
	}
	existing := parseHubFolders(a.Extra)
	if existing.Valid() && existing.MatchesSettings() {
		return existing, nil
	}
	if err := ValidateCredentials(a.Type, a.Credentials); err != nil {
		return HubFolders{}, err
	}
	want := db.GetSettings().Paths.Normalize()
	wantTemp := want.TempRoot()
	movie, err := EnsureFolderPath(a.Type, want.MovieRoot, a.Credentials)
	if err != nil {
		return HubFolders{}, fmt.Errorf("创建电影根目录 %s 失败: %w", want.MovieRoot, err)
	}
	tv, err := EnsureFolderPath(a.Type, want.TVRoot, a.Credentials)
	if err != nil {
		return HubFolders{}, fmt.Errorf("创建剧集根目录 %s 失败: %w", want.TVRoot, err)
	}
	temp, err := EnsureFolderPath(a.Type, wantTemp, a.Credentials)
	if err != nil {
		return HubFolders{}, fmt.Errorf("创建暂存目录 %s 失败: %w", wantTemp, err)
	}
	rootName := FirstSegment(want.MovieRoot)
	root, err := EnsureFolderPath(a.Type, rootName, a.Credentials)
	if err != nil {
		root = existing.Root
	}
	folders := HubFolders{
		Root: root, RootName: rootName,
		MovieRoot: want.MovieRoot, TVRoot: want.TVRoot, TempRoot: wantTemp,
		Movie: movie, TV: tv, Temp: temp,
	}
	extra := map[string]any{}
	for k, v := range a.Extra {
		extra[k] = v
	}
	extra["hubFolders"] = folders
	if _, err := db.DB.Exec("UPDATE drive_accounts SET extra_json = ?, updated_at = datetime('now') WHERE id = ?", db.ToJSON(extra), accountID); err != nil {
		return HubFolders{}, err
	}
	core.LogInfo("Drive", fmt.Sprintf("%s 已就绪目录 电影:%s 剧集:%s 暂存:%s", a.Name, want.MovieRoot, want.TVRoot, wantTemp), map[string]any{"accountId": accountID})
	core.Bus.Publish("drive", map[string]any{"action": "folders_ready", "id": accountID})
	return folders, nil
}

func parseHubFolders(extra map[string]any) HubFolders {
	var out HubFolders
	if extra == nil {
		return out
	}
	raw, ok := extra["hubFolders"]
	if !ok || raw == nil {
		return out
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	return out
}

// GetHubFolders 读取已保存的目录映射（不发起网络请求）。
func GetHubFolders(accountID int64) HubFolders {
	a, err := GetAccount(accountID, false)
	if err != nil {
		return HubFolders{}
	}
	return parseHubFolders(a.Extra)
}

// SetupHubFoldersAfterBind 在绑定/更新凭据后调用，异步创建目录，不阻塞登录流程。
func SetupHubFoldersAfterBind(accountID int64) {
	go func() {
		if _, err := EnsureHubFolders(accountID); err != nil {
			core.LogWarn("Drive", fmt.Sprintf("自动创建媒体目录失败（不影响登录）: %v", err))
		}
	}()
}

// RefreshHubFoldersForAllAccounts 在媒体根目录设置变更后调用，为所有已绑定账号异步重建目录映射。
func RefreshHubFoldersForAllAccounts() {
	accounts, err := ListAccounts(false)
	if err != nil {
		return
	}
	for _, a := range accounts {
		SetupHubFoldersAfterBind(a.ID)
	}
}
