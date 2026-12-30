<div align="center">

![PanShelve 图标](./asset/logo.png)

# PanShelve

**把网盘影视自动整理成 Jellyfin / Emby 媒体库。**

搜索与订阅 → 转存 → TMDB 刮削归位 → 生成 `.strm` → 直接播放

</div>

<p align="center">    
  <img src="./asset/flow.svg" width="100%" alt="PanShelve 工作流程：发现资源、转存网盘、TMDB 刮削归位、同步本地 strm、Jellyfin 播放">    
</p>

PanShelve 面向个人 NAS 与家庭影音场景：把夸克、百度、115、阿里云盘中的影视资源，通过 Telegram 频道订阅、关键词搜索或分享链接转存到自己的网盘，借助 TMDB 刮削自动命名归位，并生成直链 `.strm` 供 Jellyfin / Emby 播放；也可按网盘原目录结构把资源下载到本地。

## 快速开始

### Docker Compose（推荐）

使用镜像 `ghcr.io/jiagewang/panshelve:latest`，新建 `docker-compose.yml`：

```yaml
services:
  panshelve:
    container_name: panshelve
    image: ghcr.io/jiagewang/panshelve:latest
    restart: unless-stopped
    ports:
      - "8099:8099"
    environment:
      PUID: 1000   # 与宿主机目录属主一致（id -u / id -g）
      PGID: 1000
      INIT_ADMIN_USER: "admin"
      INIT_ADMIN_PASSWORD: "panshelve2026"  # ≥8 位，首次登录无需改密
    volumes:
      - ./data:/data  # 数据库、密钥与初始密码，务必备份
      - ./media/strm/movies:/media/strm/movies  # strm 电影导出目录，供 Jellyfin / Emby 扫描
      - ./media/strm/tv:/media/strm/tv  # strm 剧集导出目录，供 Jellyfin / Emby 扫描
      - ./media/downloads/movies:/media/downloads/movies  # 「保存到本地」电影下载目录
      - ./media/downloads/tv:/media/downloads/tv  # 「保存到本地」剧集下载目录
```



```bash
mkdir -p data media/strm/movies media/strm/tv media/downloads/movies media/downloads/tv
docker compose up -d
```

打开 `http://<主机 IP>:8099`，用 `admin` / `panshelve2026` 登录，首次登录无需改密，系统设置中的本地目录也已默认对齐上述 `volumes`，开箱即用（存量库升级时空路径会自动补齐）。账号密码仅首次建库生效，之后可在「系统设置 → 管理员密码」修改；部署到公网前请务必改掉默认密码。

> 无需配置 `JWT_SECRET` 或对外基址：程序自动生成并持久化密钥到 `./data/.jwt_secret`（同时用于 JWT 签名与网盘凭据加密），`.strm` 播放地址自动取运行地址与端口。**请备份 `./data`**，丢失密钥需重新授权网盘。

## 三步接入 Jellyfin / Emby

1. **绑定网盘**：「网盘授权」扫码或导入凭据，支持夸克 / 百度 / 115 / 阿里云盘（每种网盘一个账号，后台自动续签）。
2. **填 TMDB API Key**：「系统设置 → 元数据刮削」，用于获取标题、海报、季集与官方集名。
3. **同步 strm**：默认已对齐 `/media/strm/movies`、`/media/strm/tv`，点「立即同步」；在 Jellyfin / Emby 中把宿主机 `./media/strm/movies`、`./media/strm/tv` 分别添加为电影库和剧集库。

> 网页填写的是**容器内绝对路径**，默认与 `docker-compose.yml` 挂载一致；如自定义需保持两侧一致。`.strm` 内是带签名的稳定播放地址，播放时 PanShelve 实时换取网盘直链并透传 Range；只需保证 Jellyfin 能访问该地址。更换访问地址或端口后，点一次「立即同步」即可刷新。

**保存到本地**：默认已映射 `/media/downloads/movies`、`/media/downloads/tv`，在媒体库详情点「保存到本地」即可（按网盘原目录结构与文件名下载，并在「任务管理」生成任务实时跟踪进度与速度，支持暂停、继续与断点续传）。

## 日常使用

### 资源搜索与转存

- 在「资源搜索」输入片名或发行标签，可按网盘类型、分辨率、画质 / 语言、最低评分、体积区间筛选并排序；按 `Ctrl/Cmd + K` 可快速跳转搜索。
- 点击「粘贴分享链接」，在弹窗中填入网盘分享地址（如 `https://pan.quark.cn/s/...`），确认后直接解析并按常规转存流程处理。
- 转存进度按「转存中 → 刮削中 → 重命名 → 已完成」展示；在「任务管理」可按状态或关键词查看任务，并暂停、继续或重试。

### 订阅频道

「订阅频道」可单个添加 Telegram 公开频道，也可粘贴 JSON / 上传 `.json` 批量导入（重复自动跳过）：

```json
[
  { "name": "115网盘资源分享频道", "id": "Lsp115" },
  { "name": "我的频道", "url": "https://t.me/s/mychannel" }
]
```

- `name`（或 `title` / `channel`）：频道名称，可省略，缺省用频道标识。
- `id` 或 `url` 二选一：频道标识、`@alias`、`t.me/alias` 或完整 `https://t.me/s/alias`，均规范化为 `https://t.me/s/<alias>`。
- 支持 `{"channels": [...]}` / `{"items": [...]}` 包装；`"enabled": false` 可在导入后禁用该频道。
- 频道列表可按启用状态筛选与搜索；点击「立即扫描全部」抓取新资源，也可单独启用或停用频道。

### 媒体库与系统设置

- 「媒体库」展示已归位作品，可按全部 / 电影 / 剧集与片名筛选，进入作品详情、季目录与分集列表；可删除网盘资源并移出媒体库，或在详情页点「保存到本地」。
- 「系统设置」集中管理 TMDB API Key、`.strm` 目录与同步、管理员密码及运行偏好，修改后自动实时保存；「系统日志」可按级别、模块与关键词过滤运行记录。

## 界面

<p align="center">    
  <img src="./asset/library.png" width="49%" alt="媒体库海报墙">    
  <img src="./asset/search.png" width="49%" alt="资源搜索与转存">    
</p>    
<p align="center">    
  <img src="./asset/season-detail.png" width="49%" alt="季详情与分集列表">    
  <img src="./asset/settings-strm.png" width="49%" alt="strm 目录与同步设置">    
</p>

<details>

<summary>更多界面</summary>

| 首页总览                    | 作品详情                           |
| ----------------------- | ------------------------------ |
| ![首页](./asset/home.png) | ![作品详情](./asset/tv-detail.png) |

| 任务队列                      | 网盘授权                        | 系统设置                          |
| ------------------------- | --------------------------- | ----------------------------- |
| ![任务队列](./asset/jobs.png) | ![网盘授权](./asset/drives.png) | ![系统设置](./asset/settings.png) |

</details>

## 核心能力

- **收片**：订阅 Telegram 公开频道 + 关键词聚合搜索 + 粘贴分享链接直转，入索引前验链去重、按画质评分排序。
- **整理**：TMDB 刮削，按 Jellyfin 规范目录（`电影名 (年份)/`、`剧名 (年份)/Season 01/`）与自定义命名模板自动重命名归位；转存完成后自动扫描网盘并刮削，中断任务支持暂停、继续与失败重试。
- **播放**：按有效账号与扫描范围导出电影 / 剧集两个本地 `.strm` 目录，原子写入、定时同步；只清理由 PanShelve 生成的过期 `.strm`，不触碰用户文件。
- **本地下载**：在媒体库按网盘原目录结构与文件名下载到本地，任务管理实时跟踪下载进度与速度，支持断点续传。

<details>

<summary>环境变量</summary>

| 变量                    | 默认值             | 说明                                                 |
| --------------------- | --------------- | -------------------------------------------------- |
| `PORT`                | `8099`          | 监听端口，也是 `.strm` 自动使用的端口                            |
| `PUID` / `PGID`       | `1000` / `1000` | 与宿主机挂载目录属主一致（`id -u` / `id -g`）                    |
| `WRITABLE_DIRS`       | 空               | 可选兜底：挂载目录属主与 `PUID/PGID` 不一致时，启动时修正这些容器内目录属主（空格分隔） |
| `INIT_ADMIN_USER`     | `admin`         | 初始管理员用户名                                           |
| `INIT_ADMIN_PASSWORD` | `panshelve2026` | 初始管理员密码（≥8 位且非占位符）；显式设置则首登无需改密，留空则生成随机密码并强制首登改密    |
| `PROXY_URL`           | 空               | 国内 NAS 访问 TMDB / Telegram 的代理                      |
| `TRUST_PROXY_HEADERS` | `0`             | 仅可信反代下开启，采信 `X-Forwarded-*`                        |
| `CORS_ORIGINS`        | 空               | 额外允许的跨域来源，逗号分隔                                     |

</details>

## 鸣谢

设计与实现参考了以下开源社区项目：

- [LitePan](https://github.com/Ponphil/LitePan) — `.strm` 写入播放地址、播放网关换取网盘直链与 Range 代理
- [CloudSaver](https://github.com/jiangrui1994/CloudSaver) — 订阅频道聚合搜索与网盘转存流程
- [SmartStrm](https://github.com/Cp0204/SmartStrm) — 本地 `.strm` 目录同步与媒体库接入实践
- [Quark-Auto-Save](https://github.com/Cp0204/quark-auto-save) — 自动转存与命名整理思路
- [OpenList](https://github.com/OpenListTeam/OpenList) — 多网盘目录与直链生态

目录规范遵循 [Jellyfin](https://github.com/jellyfin/jellyfin) / [Emby](https://emby.media/)，元数据来自 [TMDB](https://www.themoviedb.org/)。感谢所有提出建议与反馈的用户。

## 安全与免责

网盘凭据加密存储、不上传第三方；管理界面使用 HttpOnly Cookie，改密即吊销旧会话；`.strm` 播放地址经 HMAC 签名，仅放行已授权账号中的指定文件。

仅供个人学习与家庭内部使用，不提供、不存储、不分发任何影视内容；请遵守所用网盘平台服务条款与当地法律法规，软件按「现状」提供。
