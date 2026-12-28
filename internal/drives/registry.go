package drives

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

type Account struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Type        DriveType      `json:"type"`
	Status      string         `json:"status"`
	Credentials Credentials    `json:"credentials,omitempty"`
	Extra       map[string]any `json:"extra"`
	LastCheckAt *string        `json:"lastCheckAt"`
	LastError   *string        `json:"lastError"`
	CreatedAt   string         `json:"createdAt"`
	UpdatedAt   string         `json:"updatedAt"`
}

var adapters = map[DriveType]Adapter{
	Baidu:  &baiduAdapter{},
	Pan115: &pan115Adapter{},
	Quark:  &quarkAdapter{},
	Aliyun: &aliyunAdapter{},
}

func GetAdapter(t DriveType) (Adapter, bool) {
	a, ok := adapters[t]
	return a, ok
}

// ParseByType 按指定网盘类型解析分享链接，用于修复历史数据中的链接粘连。
func ParseByType(t DriveType, raw string) *ShareParseResult {
	if a, ok := adapters[t]; ok {
		return a.ParseShareUrl(raw)
	}
	return nil
}

// ParseShareFromURL 从资源记录的分享地址还原完整解析信息（含提取码与网盘特有的目录片段），
// 确保预览与转存阶段与粘贴分享时读取的是同一份目录范围。
func ParseShareFromURL(t DriveType, raw, code, passcode string) *ShareParseResult {
	p := ParseByType(t, raw)
	if p == nil {
		p = &ShareParseResult{Drive: t, URL: raw, ShareCode: code, Passcode: passcode}
	} else {
		if code != "" {
			p.ShareCode = code
		}
		if passcode != "" {
			p.Passcode = passcode
		}
	}
	return p
}

func AllAdapters() map[DriveType]Adapter { return adapters }

func scanAccount(row interface{ Scan(...any) error }, withSecrets bool) (Account, error) {
	var a Account
	var enc, extra string
	var lastCheck, lastErr sql.NullString
	err := row.Scan(&a.ID, &a.Name, &a.Type, &a.Status, &enc, &extra, &lastCheck, &lastErr, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return a, err
	}
	if withSecrets {
		plain, err := core.DecryptCredential(enc)
		if err != nil {
			return a, err
		}
		_ = dbToCreds(plain, &a.Credentials)
	}
	db.ParseJSON(extra, &a.Extra)
	if a.Extra == nil {
		a.Extra = map[string]any{}
	}
	if lastCheck.Valid {
		a.LastCheckAt = &lastCheck.String
	}
	if lastErr.Valid {
		a.LastError = &lastErr.String
	}
	return a, nil
}

func dbToCreds(plain string, out *Credentials) error {
	if *out == nil {
		*out = Credentials{}
	}
	return json.Unmarshal([]byte(plain), out)
}

const accountCols = "id, name, type, status, credentials_enc, extra_json, last_check_at, last_error, created_at, updated_at"

func ListAccounts(withSecrets bool) ([]Account, error) {
	rows, err := db.DB.Query("SELECT " + accountCols + " FROM drive_accounts ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows, withSecrets)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

func GetAccount(id int64, withSecrets bool) (Account, error) {
	return scanAccount(db.DB.QueryRow("SELECT "+accountCols+" FROM drive_accounts WHERE id = ?", id), withSecrets)
}

// ReloadAccount 重新读取账号（含最新滚动 Cookie），用于任务多阶段之间同步凭据。
func ReloadAccount(id int64) *Account {
	a, err := GetAccount(id, true)
	if err != nil {
		return nil
	}
	return &a
}

func FindAccountByType(t DriveType) (*Account, error) {
	row := db.DB.QueryRow("SELECT "+accountCols+" FROM drive_accounts WHERE type = ? AND status = 'ok' ORDER BY id ASC LIMIT 1", t)
	a, err := scanAccount(row, true)
	if errors.Is(err, sql.ErrNoRows) {
		row = db.DB.QueryRow("SELECT "+accountCols+" FROM drive_accounts WHERE type = ? ORDER BY id ASC LIMIT 1", t)
		a, err = scanAccount(row, true)
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ValidateCredentials 防止空凭据或残缺登录 Cookie 覆盖已保存的账号。
func ValidateCredentials(t DriveType, creds Credentials) error {
	if len(creds) == 0 {
		return errors.New("凭据为空，拒绝保存账号")
	}
	hasValue := false
	for _, v := range creds {
		if strings.TrimSpace(v) != "" {
			hasValue = true
			break
		}
	}
	if !hasValue {
		return errors.New("凭据为空，拒绝保存账号")
	}
	if c := creds.Cookie(); c != "" {
		parsed := core.ParseCookieHeader(c)
		switch t {
		case Quark:
			if parsed["__pus"] == "" && parsed["__puus"] == "" {
				return errors.New("夸克 Cookie 缺少 __pus / __puus，拒绝覆盖已保存登录态")
			}
		case Baidu:
			if parsed["BDUSS"] == "" {
				return errors.New("百度 Cookie 缺少 BDUSS，拒绝覆盖已保存登录态")
			}
		case Pan115:
			if parsed["UID"] == "" && parsed["SEID"] == "" {
				return errors.New("115 Cookie 缺少 UID / SEID，拒绝覆盖已保存登录态")
			}
		}
	}
	return nil
}

func CreateAccount(name string, t DriveType, creds Credentials, extra map[string]any) (Account, error) {
	if _, ok := adapters[t]; !ok {
		return Account{}, errors.New("不支持的网盘类型: " + string(t))
	}
	if err := ValidateCredentials(t, creds); err != nil {
		return Account{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Account{}, errors.New("账号名称不能为空")
	}
	if existing, err := FindAccountByType(t); err == nil && existing != nil {
		return Account{}, fmt.Errorf("%s 已登录账号「%s」，每种网盘仅允许一个账号；请删除已有账号或重新授权覆盖凭据", Label(t), existing.Name)
	}
	enc, err := core.EncryptCredential(db.ToJSON(creds))
	if err != nil {
		return Account{}, err
	}
	if extra == nil {
		extra = map[string]any{}
	}
	res, err := db.DB.Exec("INSERT INTO drive_accounts (name, type, status, credentials_enc, extra_json) VALUES (?, ?, 'unknown', ?, ?)",
		name, t, enc, db.ToJSON(extra))
	if err != nil {
		return Account{}, err
	}
	id, _ := res.LastInsertId()
	core.LogInfo("Drive", "已添加网盘账号 "+name, map[string]any{"type": t})
	core.Bus.Publish("drive", map[string]any{"action": "created", "id": id})
	return GetAccount(id, false)
}

func UpdateCredentials(id int64, creds Credentials, extra map[string]any) (Account, error) {
	a, err := GetAccount(id, false)
	if err != nil {
		return Account{}, err
	}
	if err := ValidateCredentials(a.Type, creds); err != nil {
		return Account{}, err
	}
	enc, err := core.EncryptCredential(db.ToJSON(creds))
	if err != nil {
		return Account{}, err
	}
	if extra != nil {
		_, err = db.DB.Exec("UPDATE drive_accounts SET credentials_enc = ?, extra_json = ?, status = 'unknown', last_error = NULL, updated_at = datetime('now') WHERE id = ?",
			enc, db.ToJSON(extra), id)
	} else {
		_, err = db.DB.Exec("UPDATE drive_accounts SET credentials_enc = ?, status = 'unknown', last_error = NULL, updated_at = datetime('now') WHERE id = ?", enc, id)
	}
	if err != nil {
		return Account{}, err
	}
	core.Bus.Publish("drive", map[string]any{"action": "updated", "id": id})
	return GetAccount(id, false)
}

func DeleteAccount(id int64) error {
	res, err := db.DB.Exec("DELETE FROM drive_accounts WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("网盘账号不存在")
	}
	core.Bus.Publish("drive", map[string]any{"action": "deleted", "id": id})
	return nil
}

// updateCredentialsSilently 仅更新加密凭据，不改动账号状态与校验时间（用于滚动 Cookie 回写）。
func updateCredentialsSilently(id int64, creds Credentials) error {
	a, err := GetAccount(id, false)
	if err != nil {
		return err
	}
	if err := ValidateCredentials(a.Type, creds); err != nil {
		return err
	}
	enc, err := core.EncryptCredential(db.ToJSON(creds))
	if err != nil {
		return err
	}
	_, err = db.DB.Exec("UPDATE drive_accounts SET credentials_enc = ?, updated_at = datetime('now') WHERE id = ?", enc, id)
	return err
}

func credentialsEqual(a, b Credentials) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// accountRefreshLocks 同时用于手动检测、定时检测与保活续签：
// 阿里云盘 refresh_token 为轮换式凭据，并发换取会互相失效，必须串行化。
var accountRefreshLocks sync.Map // accountID -> *sync.Mutex

func init() {
	// 业务接口触发阿里云盘无感续签后，安全回写新凭据（仅在库中仍是旧票时写入）。
	aliyunPersistHook = func(old, next Credentials) {
		if next["refreshToken"] == "" || credentialsEqual(old, next) {
			return
		}
		list, err := ListAccounts(true)
		if err != nil {
			return
		}
		for _, a := range list {
			if a.Type != Aliyun {
				continue
			}
			if a.Credentials["refreshToken"] != old["refreshToken"] && a.Credentials["accessToken"] != old["accessToken"] {
				continue
			}
			// 库中 refresh_token 已被其它流程轮换过，则不覆盖，防止把旧票写回。
			if a.Credentials["refreshToken"] != "" && a.Credentials["refreshToken"] != old["refreshToken"] {
				continue
			}
			if err := updateCredentialsSilently(a.ID, next); err == nil {
				core.LogInfo("Drive", a.Name+" 访问令牌已无感续签")
				core.Bus.Publish("drive", map[string]any{"action": "refreshed", "id": a.ID})
			}
		}
	}
}

func CheckAccount(id int64) (AuthCheckResult, error) {
	lockAny, _ := accountRefreshLocks.LoadOrStore(id, &sync.Mutex{})
	lock := lockAny.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()
	return checkAccountUnlocked(id)
}

// checkAccountUnlocked 执行账号完整检测；调用方必须已持有 accountRefreshLocks[id]。
// keepAliveAccount 复用此函数，避免持锁后再次调用 CheckAccount 造成同协程自死锁。
func checkAccountUnlocked(id int64) (AuthCheckResult, error) {
	a, err := GetAccount(id, true)
	if err != nil {
		return AuthCheckResult{}, err
	}
	adapter := adapters[a.Type]
	result, err := adapter.CheckAuth(a.Credentials)
	if err != nil {
		result = AuthCheckResult{Valid: false, Message: err.Error()}
	}
	if !result.Valid && !result.NetworkError {
		// 百度 / 阿里云盘 / 夸克均可通过 RefreshAuth 免扫码续签，避免误标过期。
		if refreshed, rerr := adapter.RefreshAuth(a.Credentials); rerr == nil && len(refreshed) > 0 {
			if recheck, err := adapter.CheckAuth(refreshed); err == nil && recheck.Valid {
				if recheck.Refreshed != nil {
					refreshed = recheck.Refreshed
				}
				result = AuthCheckResult{Valid: true, Message: recheck.Message, Refreshed: refreshed}
			}
		}
	}
	// 只有新凭据确实落库成功，才允许把账号标为「有效」，
	// 保证图标状态与数据库中保存的登录态一致（不用失效的旧凭据冒充有效）。
	// 比较完整凭据映射（而非仅 Cookie），使仅补齐 bdstoken 的场景也能持久化。
	if result.Refreshed != nil && !credentialsEqual(result.Refreshed, a.Credentials) {
		if werr := updateCredentialsSilently(id, result.Refreshed); werr != nil {
			core.LogWarn("Drive", a.Name+" 续签凭据回写失败: "+werr.Error())
			result = AuthCheckResult{Valid: false, Message: "登录态已刷新但保存失败，请重新检测"}
		}
	}
	// 网络抖动时保留原状态，仅记录告警，避免把在线账号误判成「已过期」
	if result.NetworkError && !result.Valid {
		core.LogWarn("Drive", a.Name+" 凭据检测网络异常，保留原状态: "+result.Message)
		return result, nil
	}
	status := "expired"
	var lastErr any = result.Message
	if result.Valid {
		status = "ok"
		lastErr = nil
	}
	_, _ = db.DB.Exec("UPDATE drive_accounts SET status = ?, last_check_at = datetime('now'), last_error = ?, updated_at = datetime('now') WHERE id = ?",
		status, lastErr, id)
	if !result.Valid {
		core.LogWarn("Drive", a.Name+" 凭据校验失败: "+result.Message)
	} else {
		// 登录有效后自动准备配置的电影/剧集/暂存目录，供后续转存使用。
		SetupHubFoldersAfterBind(id)
	}
	core.Bus.Publish("drive", map[string]any{"action": "checked", "id": id, "status": status})
	return result, nil
}

func CheckAllAccounts() {
	list, err := ListAccounts(false)
	if err != nil {
		return
	}
	for _, a := range list {
		_, _ = CheckAccount(a.ID)
	}
}

func isNetworkFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, kw := range []string{"timeout", "timed out", "deadline", "connection", "connect:", "no such host", "eof", "network", "网络", "连接"} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

// KeepAliveAccounts 主动为所有支持免扫码续期的账号刷新登录态，使其长期保持在线：
//   - 夸克：用长效 __pus 换发短期 __puus（每 15 分钟）
//   - 百度：用长效 BDUSS 滚动换发 STOKEN / PTOKEN 与 bdstoken
//   - 阿里云盘：用 refresh_token 滚动换发 access_token / refresh_token
func KeepAliveAccounts() {
	list, err := ListAccounts(true)
	if err != nil {
		return
	}
	for _, a := range list {
		keepAliveAccount(a.ID)
	}
}

func keepAliveAccount(id int64) {
	lockAny, _ := accountRefreshLocks.LoadOrStore(id, &sync.Mutex{})
	lock := lockAny.(*sync.Mutex)
	lock.Lock()
	defer lock.Unlock()

	a, err := GetAccount(id, true)
	if err != nil || len(a.Credentials) == 0 {
		return
	}
	if a.Type != Quark && a.Type != Baidu && a.Type != Aliyun {
		return
	}
	if a.Type == Aliyun && a.Credentials["refreshToken"] == "" {
		return
	}
	if a.Type != Aliyun && a.Credentials.Cookie() == "" {
		return
	}
	adapter := adapters[a.Type]
	refreshed, err := adapter.RefreshAuth(a.Credentials)
	if err == nil && len(refreshed) > 0 {
		// 阿里云盘换票后复核一次新 access_token，确认确实可用再回写
		if a.Type == Aliyun {
			if check, cerr := adapter.CheckAuth(refreshed); cerr == nil && check.Valid {
				if check.Refreshed != nil {
					refreshed = check.Refreshed
				}
			} else {
				err = fmt.Errorf("阿里云盘续签后复核失败")
			}
		}
	}
	if err == nil && !credentialsEqual(refreshed, a.Credentials) {
		if werr := updateCredentialsSilently(a.ID, refreshed); werr != nil {
			core.LogWarn("Drive", a.Name+" 登录态续签回写失败: "+werr.Error())
			return
		}
		core.LogInfo("Drive", a.Name+" 登录态已自动续签")
		core.Bus.Publish("drive", map[string]any{"action": "refreshed", "id": a.ID})
		if a.Status != "ok" {
			_, _ = db.DB.Exec("UPDATE drive_accounts SET status = 'ok', last_error = NULL, last_check_at = datetime('now') WHERE id = ?", a.ID)
			core.Bus.Publish("drive", map[string]any{"action": "checked", "id": a.ID, "status": "ok"})
		}
		return
	}
	if err != nil {
		msg := err.Error()
		if isNetworkFailure(err) || strings.Contains(msg, "缺少夸克长效登录 Cookie") || strings.Contains(msg, "续签失败") {
			core.LogWarn("Drive", a.Name+" 保活请求失败（保留原登录态）: "+msg)
			return
		}
		// 明确判定凭据失效时再走完整检测（已持账号锁，调用无锁版本避免自死锁）
		_, _ = checkAccountUnlocked(a.ID)
	}
}

// KeepAliveAliyunAccounts 高频续签阿里云盘账号：其 access_token 有效期较短，
// 且分享转存/媒体库扫描均依赖该令牌，5 分钟滚动刷新可避免中途出现 AccessTokenExpired。
func KeepAliveAliyunAccounts() {
	list, err := ListAccounts(true)
	if err != nil {
		return
	}
	for _, a := range list {
		if a.Type == Aliyun && a.Credentials["refreshToken"] != "" {
			keepAliveAccount(a.ID)
		}
	}
}

// KeepAliveQuarkAccounts 保留旧入口名，实际覆盖全部支持自动续期的网盘。
func KeepAliveQuarkAccounts() { KeepAliveAccounts() }
