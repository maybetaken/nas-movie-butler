# 电影小管家（nas-movie-butler）

给家里老人用的极简影视页面：输入片名，点一下，自动找片源、测下载速度，下载到 NAS；太慢或没速度就自动换下一个版本/下一个片源。还有一个**完全手动**的追剧清单。

下载由 **NAS 上已有的迅雷**完成，本容器不打包迅雷引擎、不需要特权模式、不需要映射下载目录：

| 进程 | 作用 |
| --- | --- |
| `nas-movie-butler` | 网页、多片源搜索、准确度判断、测速换源、手动追剧清单 |
| `xunlei-api`（仅非绿联 NAS） | 回环适配层，把群晖式迅雷网页接口转成普通 REST API；绿联模式不会启动它 |

- **绿联 NAS（UGOS Pro 内置迅雷）**：应用直接调用 UGOS 网关里的迅雷接口（`/ugreen/v1/thunder/...`）。
- **其他 NAS（群晖式迅雷网页，通常 2345 端口）**：容器里额外启动 `xunlei-api`，由它转发到 NAS 上的迅雷。
- 迅雷账号由你自己在 NAS 迅雷里登录，本程序不接触、不保存迅雷账号密码。

> **安全提醒**：不要使用 Docker Hub 上的 `cnk3x/xunlei:latest` 镜像。排查期间拉到的这个 tag 里含有混淆入口脚本 `/cz0a.sh`、`/jz3y.sh`，会后台下载 `raw.githubusercontent.com/nkhandwe/gh-grabber/main/loader.sh`，属于供应链投毒。本项目**不使用该镜像**。如果之前拉过，请删除：`docker rmi cnk3x/xunlei:latest`。

---

## 已实现的功能

### 1. 老人用的极简页面
- 大字号、大按钮，首页只有一个搜索框和“找电影”按钮。
- 搜索结果突出一个“最合适”的版本，其余可选版本排在下面；“可能不是这部”的结果单独折叠并提示。
- 下载页只显示“正在找片源 / 正在下载 / 下载好了 / 这次没成功”，不暴露磁力链接、参数或英文报错。
- “我的下载”列出全部下载记录与进度。
- 适配手机、平板、桌面；支持 Home Assistant 侧边栏（Ingress）嵌入。

### 2. 多片源搜索与自动换源
- 主片源：**黑马磁力**，默认 `https://heimaoo.top`（`HEIMA_BASE_URL` 可改）。这个镜像资源更全，搜索时会先经过站点自带的浏览器验证（LETSCHA），程序会自动完成并带着会话继续查详情页。
  - 如果改用会触发 Cloudflare 人机验证的镜像（例如 `https://heimamo.top`），服务器直连会得到 403，页面会提示“黑马磁力这次没连上（网站要求人机验证），已自动从备用片源找到结果”。
  - 对 Cloudflare 镜像可在 `.env` 填 `HEIMA_COOKIE`（在能正常打开并完成验证的浏览器里，复制搜索请求的 Cookie，需同时包含 `cf_clearance` 和 `JSESSIONID`；Cookie 会过期，过期后重新复制并重启容器即可）。黑马始终是主站，会优先于备用源搜索和排序。
  - 黑马镜像经常更换域名；如果 `heimaoo.top` 以后不能用了，把 `HEIMA_BASE_URL` 改成新的黑马地址即可。
- 备用片源：**Bitsearch**（`https://bitsearch.eu`）和 **Nyaa**（`https://nyaa.si`），可改地址。
- 三个源并发搜索，同一个 infohash 合并去重；黑马搜索结果标题前的广告前缀（如 `【更多高清影视请访问 ...】`）会自动去掉后再评分。
- **自动屏蔽色情/成人内容**：标题、磁力里的文件名（dn）、迅雷解析出的文件名都会检查；带有成人关键词、约炮/上门服务广告或成人广告域名的结果直接丢弃，不会出现在搜索结果、追剧清单或下载任务里。直接搜索成人词也会提示不支持。

### 3. 内容准确度
1. **片名评分**：区分“高度匹配 / 可能相关 / 可能不是这部”；续集（如搜《流浪地球》时的《流浪地球2》《流浪地球Ⅱ》）、合集拼盘、预告/花絮/枪版/TS/原声、字幕/程序文件、爱奇艺 QSV 等专有格式会降权或直接隐藏。
2. **自动下载白名单**：只有“高度匹配”且非垃圾结果才进入自动换源队列。
3. **迅雷解析预检**：创建任务前先让迅雷解析磁力，检查真实文件名和大小；标题写《流浪地球》但内容实际是续集时直接拒绝，不创建任务。
4. **人工兜底**：没有高匹配结果时不硬推，引导换片名或手动核对选择。

### 4. 测速与自动换源
默认参数（都可调）：

| 配置 | 默认 | 说明 |
| --- | --- | --- |
| `MIN_SPEED_KBPS` | `100` | 最低速度 100 KB/s |
| `SPEED_GRACE_SECONDS` | `50` | 创建任务后先等 50 秒再判慢（有些种子要 40 秒左右才连上节点） |
| `SLOW_WINDOW_SECONDS` | `10` | 连续 10 秒低于阈值就换下一个 |
| `TRIAL_TIMEOUT_SECONDS` | `150` | 单个版本最长测试时间 |
| `MAX_ATTEMPTS` | `5` | 一个下载最多尝试几个候选 |
| `XUNLEI_MAX_ACTIVE_TASKS` | `5` | 迅雷同时下载/等待任务上限；队列满时直接提示，不再把排队误判成“没速度” |

流程：按“黑马磁力 → 备用源”交错排序候选 → 解析预检 → 在 NAS 迅雷默认目录创建任务 → 轮询速度：
（黑马有些镜像只给裸磁力，程序会自动补上公共 tracker 和文件名；实测这类种子要 30–45 秒才连上节点，所以观察期默认 50 秒。）
- 观察期后连续两次 ≥ 阈值 → 保留任务，进入下载；
- 连续低速 → 删除该测试任务及临时文件，换下一个候选；
- 解析失败 / 内容不符 / 没速度 / 出错 → 换下一个；
- 提交后正式下载中途失败 → 清理失败任务并继续换下一个；
- 开始前如果 NAS 迅雷已有 5 个（可调）任务在下载/排队 → 直接提示“迅雷队列已满，请先等一个完成或暂停”，不会再把排队误判成测试失败；
- 全部失败 → 提示“这次没能下载成功”，并给出尝试摘要；
- 老人点“立即下载这个版本”后不需要再操作，可以关掉页面。

**保存位置**：
- 绿联：默认选迅雷里带“迅雷下载”的文件夹（例如 `/volume1/迅雷下载/`）；可用 `XUNLEI_DEFAULT_DIR` 指定其他文件夹（写迅雷里的真实路径）。
- 其他 NAS：自动选第一个可写目录，也可用 `XUNLEI_DEFAULT_DIR` 指定。

### 5. 追剧清单（全部手动触发）
> 没有任何后台定时器、轮询任务或自动下载。加入清单、搜索片源、下载每一集，都必须由用户点击按钮触发。

入口：顶部导航“追剧清单”，或搜到电视剧后点结果区右上角“加入追剧清单”。

- **加入清单**：只保存名字，不发任何网络请求，不创建任务。
- **查找新集**：用户点击后才去片源网站搜一次；识别标题里的集数写法（`S02E03`、`EP05`、`第12集`、`第十二集`、`第二季`、`全46集`、`S02` 等），列出找到的剧集；这一步**不会下载**。
- **下载这一集 / 下载合集**：用户点哪一集，才下载哪一集，继续走完整的测速换源流程。
- 列表会显示每集是“可下载 / 下载中 / 已下载 / 上次没成功 / 已取消”；失败或取消的集可以手动点“重新下载”。
- “不再追了”：从清单移除，并取消从该清单已开始的下载。
- 服务重启后只保留剧名和已下载记录，不保留上次搜到的剧集；需要再点一次“查找新集”，不会自动恢复搜索结果或自动下载。
- 已知限制：片源站只取第一页结果，很长剧目可能一次找不全；`更新至N集` 这类反复重发的更新包会忽略；主要依赖标题带集数标记。

---

## 绿联 NAS（UGOS Pro 内置迅雷）接入

绿联的迅雷在 UGOS 网关后面（默认 `http://NAS_IP:9999/ugreen/v1/thunder`），默认不暴露获取迅雷 token 的入口。需要**一次性**在 NAS 上通过 SSH 加一段 nginx 配置，只允许局域网带密钥的请求读取本地 `127.0.0.1:5050` 的迅雷页面；不新增常驻进程，也不会阻止 NAS 休眠或关机。

SSH 登录 NAS 后切到 root，执行（如已有 `/etc/nginx/conf.d/xunlei_serv.conf`）：

```bash
cp /etc/nginx/conf.d/xunlei_serv.conf /etc/nginx/conf.d/xunlei_serv.conf.bak-$(date +%Y%m%d%H%M)

RAW_KEY="$(openssl rand -hex 24)"
echo "$RAW_KEY" > /root/thunder_raw_key
chmod 600 /root/thunder_raw_key

cat >> /etc/nginx/conf.d/xunlei_serv.conf <<EOF

location = /ugreen/v1/thunder/raw/ {
    if (\$http_x_thunder_raw_key != "$RAW_KEY") { return 403; }
    allow 127.0.0.1;
    allow 192.168.1.0/24;   # 改成你的局域网网段，或只放行部署小管家的设备 IP
    deny all;
    proxy_pass http://127.0.0.1:5050/;
    proxy_set_header Host \$host;
}
EOF

nginx -t && nginx -s reload
echo "RAW_KEY=$RAW_KEY"
curl -s -H "X-Thunder-Raw-Key: $RAW_KEY" http://127.0.0.1:9999/ugreen/v1/thunder/raw/ | grep -o 'function uiauth[^}]*}' | head -c 120; echo
```

验证命令能打印 `function uiauth...` 即成功。然后在本项目 `.env` 填：

```dotenv
UGREEN_BASE_URL=http://<NAS_IP>:9999/ugreen/v1/thunder
UGREEN_RAW_KEY=<上面输出的 RAW_KEY>
```

说明：
- `RAW_KEY` 只在你家局域网内有效，不要发到公开群；撤销时恢复备份文件并 reload nginx，或删除这段 `location`。
- 临时测试也可以不配 raw，改用 `UGREEN_PAN_AUTH=<浏览器里拿到的 pan-auth>`，但该 token 约 3 天过期；长期使用请配置 raw。
- 迅雷账号登录仍在 NAS 的迅雷应用里完成，小管家只读取 token。
- 若后续固件改动导致路径不是 `/etc/nginx/conf.d/xunlei_serv.conf`，用 `ls /etc/nginx/conf.d/ | grep -i xunlei` 找对应文件。

---

## 快速开始（Docker Compose）

容器不需要 `privileged`、不需要 `cap_add`、不需要挂载下载目录，只需要 8080 端口和 `/data` 状态卷。

```bash
cd nas-movie-butler
cp .env.example .env
# 编辑 .env：绿联填 UGREEN_BASE_URL + UGREEN_RAW_KEY；其他 NAS 填 XUNLEI_BASE_URL
docker compose up -d --build
```

- 家人页面：`http://NAS_IP:8080`
- 查看日志：`docker compose logs -f`
- 停止：`docker compose down`
- 升级：更新代码后 `docker compose up -d --build`；`./data` 保留任务记录和追剧清单。
- 迅雷登录页：绿联就是 NAS 的 UGOS 网页（页面底部“管理员登录迅雷”会打开 `http://NAS_IP:9999/`）；其他 NAS 是它的迅雷网页地址。

---

## 不用 HAOS：直接在绿联 NAS 的 Docker 里运行

适合已经停用或不想依赖 HAOS、只想让电影小管家跑在绿联 NAS 上的情况。下面以 DX4600PRO 等 x86_64（amd64）机型为例，不需要 `privileged`、`cap_add` 或 host 网络。

### 1. 在电脑上构建 amd64 镜像并导出 tar

在能访问 Docker Hub 的电脑（例如已启动 Docker Desktop 的 Mac/Windows/Linux）执行：

```bash
git clone https://github.com/maybetaken/nas-movie-butler.git
cd nas-movie-butler
docker build --platform linux/amd64 -t nas-movie-butler:0.2.0 .
docker save -o nas-movie-butler-0.2.0-amd64.tar nas-movie-butler:0.2.0
```

ARM64 机型则把 `linux/amd64` 换成 `linux/arm64`，并相应调整 tar 文件名。

### 2. 把镜像导入 NAS 的 Docker

- 在绿联 Docker 的「镜像 → 导入」中选择 `nas-movie-butler-0.2.0-amd64.tar`；
- 或在 NAS 终端里执行：
  ```bash
  docker load -i /你的路径/nas-movie-butler-0.2.0-amd64.tar
  ```
- 导入成功后镜像名为 `nas-movie-butler:0.2.0`。

### 3. 创建容器（Docker Compose 推荐）

仓库根目录提供了 [`docker-compose.nas.yml`](docker-compose.nas.yml)，在 NAS 上准备好 `.env` 后执行：

```bash
cp .env.example .env
# 编辑 .env：填 UGREEN_BASE_URL、UGREEN_RAW_KEY、HEIMA_BASE_URL 等
docker compose -f docker-compose.nas.yml up -d
```

不用 compose、直接在绿联 Docker 页面创建容器时，按下面填：

| 项目 | 值 |
| --- | --- |
| 镜像 | `nas-movie-butler:0.2.0` |
| 容器名 | `nas-movie-butler` |
| 端口映射 | `8080:8080`（冲突时改宿主端口） |
| 存储卷 | `/volume1/docker/nas-movie-butler` → `/data`（保留任务和追剧记录） |
| 重启策略 | `unless-stopped` / 停止时重启 |

环境变量（把 `<NAS_IP>` 和 raw key 换成自己的）：

```dotenv
TZ=Asia/Shanghai
UGREEN_BASE_URL=http://<NAS_IP>:9999/ugreen/v1/thunder
UGREEN_RAW_KEY=<你的 raw key>
HEIMA_BASE_URL=https://heimaoo.top
MIN_SPEED_KBPS=100
SPEED_GRACE_SECONDS=50
SLOW_WINDOW_SECONDS=10
MAX_ATTEMPTS=5
```

说明：
- 容器里的 UGREEN 地址要写 NAS 的局域网 IP（例如 `http://192.168.1.10:9999/ugreen/v1/thunder`），不要写 `127.0.0.1`。
- `UGREEN_RAW_KEY` 是 NAS 上 nginx raw 入口的密钥；你之前配置过的话在 NAS `/root/thunder_raw_key` 里，或本地项目 `.env` 的 `UGREEN_RAW_KEY`。不需要把它写进代码或公开仓库。
- 前提是 NAS 上已按上文配好 nginx raw 入口；重装系统后要重新配一次。
- 访问 `http://<NAS_IP>:8080`；检查 `http://<NAS_IP>:8080/api/status`，`connected:true`、`logged_in:true` 即连接成功。
- 从 HAOS 切换到 NAS Docker 时，先把 HAOS 里的“电影小管家”停用/卸载，避免两个实例同时操作同一个迅雷。两边 `/data` 是独立的，之前的任务历史和追剧清单不会自动迁移。

---

## 在 Home Assistant OS（HAOS）里部署

HAOS 用本地加载项：`ha-addon/nas_movie_butler`（同样是一个容器）。

1. 在 HAOS 安装 Samba 或 SSH 加载项，把 `ha-addon/nas_movie_butler` 整个文件夹复制到 HAOS 的 `/addons/nas_movie_butler`。
2. Home Assistant → 设置 → 加载项 → 加载项商店 → 右上角 ⋮ → 检查更新。
3. 在“本地加载项”里找到“电影小管家”→ 安装。
4. 打开加载项“配置”页签：绿联填 `ugreen_base_url`（`http://<NAS_IP>:9999/ugreen/v1/thunder`）和 `ugreen_raw_key`；其他 NAS 填 `xunlei_base_url`。
5. 启动后点击侧边栏“电影小管家”。

详细选项见 `ha-addon/nas_movie_butler/README.md`。修改根目录源码后执行 `./scripts/sync-addon.sh` 同步。

> 本仓库里的 `ha-addon/nas_movie_butler` 是**本地加载项**：HA 的“检查更新”不会自动拉 GitHub 上的新代码。以后更新时，把仓库里的 `ha-addon/nas_movie_butler` 覆盖到 HAOS 的 `/addons/nas_movie_butler`，再在 HAOS 终端执行 `ha apps rebuild local_nas_movie_butler`（或先卸载再重装）。只改加载项 `config.yaml` 或 `options` 时，重启加载项即可。

---

## 配置项

| 环境变量 | 默认 | 说明 |
| --- | --- | --- |
| `UGREEN_BASE_URL` | 空 | 绿联内置迅雷网关：`http://<NAS_IP>:9999/ugreen/v1/thunder`；填了就走绿联模式 |
| `UGREEN_RAW_KEY` | 空 | NAS 上 nginx raw 入口的 `X-Thunder-Raw-Key` |
| `UGREEN_PAN_AUTH` | 空 | 临时测试用 pan-auth；不配 raw 时使用，约 3 天过期 |
| `UGREEN_RAW_URL` | `<base>/raw/` | 自定义 raw token 地址 |
| `UGREEN_DEVICE_SPACE` | `DEVICESPACE:1000` | 绿联迅雷设备空间常量 |
| `XUNLEI_BASE_URL` | 空 | 非绿联：群晖式迅雷网页地址（`UGREEN_BASE_URL` 为空时使用） |
| `XUNLEI_USERNAME` / `XUNLEI_PASSWORD` | 空 | 非绿联：仅当迅雷网页本身有 HTTP Basic Auth |
| `XUNLEI_DEFAULT_DIR` | 空 | 迅雷内保存目录；绿联留空默认“迅雷下载”文件夹 |
| `HEIMA_BASE_URL` | `https://heimaoo.top` | 黑马磁力地址 |
| `HEIMA_COOKIE` | 空 | 可选 Cookie（`cf_clearance=...; JSESSIONID=...`） |
| `BITSEARCH_BASE_URL` | `https://bitsearch.eu` | 备用源 |
| `NYAA_BASE_URL` | `https://nyaa.si` | 备用源 |
| `MIN_SPEED_KBPS` | `100` | 测速门槛 |
| `SPEED_GRACE_SECONDS` | `50` | 观察期 |
| `SLOW_WINDOW_SECONDS` | `10` | 低速窗口 |
| `TRIAL_TIMEOUT_SECONDS` | `150` | 单候选最长测试时间 |
| `MAX_ATTEMPTS` | `5` | 最多尝试候选数 |
| `XUNLEI_MAX_ACTIVE_TASKS` | `5` | 迅雷同时下载/等待任务上限；达到后直接提示先等一个完成或暂停，不再把排队任务误判成“没速度” |
| `SOURCE_TIMEOUT_SECONDS` | `12` | 单源搜索超时 |
| `POLL_INTERVAL_SECONDS` | `3` | 测速轮询间隔 |
| `DOWNLOAD_POLL_SECONDS` | `2` | 下载进度轮询 |

不再有 `FOLLOW_INTERVAL_*`、`FOLLOW_RETRY_*`、`FOLLOW_TICK_*` 等配置：追剧全部手动触发，不存在后台调度。

---

## 关于上架绿联应用中心

**现在比之前更接近可上架，但默认磁力源仍过不了内容审核。**

- 绿联云开发者平台（`developer.ugnas.com`，2026-05-22 上线）接受个人/团队开发者申请，Docker 应用可用 `ugcli` + `project.yaml` + `docker-compose.yaml` 打成 `.upk` 提交审核。
- 改为连接 NAS 已有迅雷后，本容器**不再需要 `privileged` / `cap_add` / host 网络 / 下载目录挂载**，符合绿联 Docker 应用的打包限制；这是上架的有利条件。
- 但仍有两个门槛：
  1. **内容合规**：审核规范禁止提供有害网络文化产品的存储、下载、播放等服务/渠道；默认接入黑马磁力、Bitsearch、Nyaa 自动找片并下载，在公开商店语境下会被认定为侵权/盗版渠道。上架版需要改成合法内容源（公有领域、官方免费内容、用户自有/已授权资源），或只保留“用户导入合法链接”的下载管理，不内置这些搜索源。
  2. **上架资料**：主体信息、隐私政策、图标、截图、自测报告、稳定性/安全测试等，需按平台流程提交审核。

自己家里用 Docker / HAOS 加载项不涉及上架审核；要正式上架绿联，建议后续单独做一个“绿联商店版”（合法源 + 按 `ugcli` 打包）。当前版本优先保证自用。

---

## 项目结构

```
nas-movie-butler/
├── Dockerfile                  # 单容器：xunlei-api（非绿联用）+ 网页应用
├── docker-compose.yml
├── .env.example / .env         # .env 是本机配置，不要提交/外传
├── docker/
│   ├── entrypoint.sh           # 读取 HA 选项、选择绿联/其他 NAS 模式、启动进程
│   └── embedded/               # 旧版“内置迅雷引擎”备用方案（默认不用）
├── scripts/sync-addon.sh       # 根目录源码 → HA 加载项目录
├── ha-addon/
│   ├── repository.yaml
│   └── nas_movie_butler/       # 可直接复制到 HAOS /addons 的本地加载项
├── app/
│   ├── main.go / config.go / server.go
│   ├── score.go                # 片名匹配、垃圾/续集/合集判断、质量评分
│   ├── sources.go              # 黑马磁力、Bitsearch、Nyaa 解析与磁力提取
│   ├── episodes.go             # 集数/季/合集识别与分组
│   ├── search.go               # 多源并发、合并排序、推荐交错
│   ├── moderation.go           # 色情/成人广告内容屏蔽（搜索、追剧、解析文件）
│   ├── jobs.go                 # 解析预检、测速换源、下载监控、取消、续跑
│   ├── follows.go              # 手动追剧清单（无后台调度）
│   ├── xunlei.go               # xunlei-api 客户端 + 后端接口
│   ├── ugreen.go               # 绿联内置迅雷客户端
│   ├── web/                    # 嵌入式前端（原生 HTML/CSS/JS）
│   ├── testdata/               # 真实页面快照 + 黑马结构夹具
│   └── *_test.go
└── third_party/
    ├── xunlei-api/             # myth815/xunlei-api @ 4fd741d（补丁版）
    └── xlp/                    # 仅旧版内置方案使用，默认镜像不包含
```

### 关于 xunlei-api 的补丁
ARM 版群晖迅雷前端签名把 16 段 seed 改成了 15 段，上游 `xunlei-api` 只接受 16 段。`third_party/xunlei-api/internal/xunlei/auth.go` 已扩展为接受 15 或 16 段，并补充测试；只影响非绿联（群晖式）模式。

---

## 测试与已验证范围

已运行并通过：
- `go test ./...` 与 `go test -race ./...`：片名匹配、磁力解析（保留原始 magnet 编码，避免绿联解析异常）、三源解析、色情/成人广告内容屏蔽（搜索词、标题、磁力 dn、追剧名、解析文件名）、搜索合并/降级、下载状态机（测速换源、内容不符拒绝、无速度、解析失败、取消、续跑、提交后失败再换源）、**手动追剧清单**（加入不搜索不下载、手动查找只列剧集、手动下载只下选中集、重启后不自动搜索/下载、移除取消任务）、绿联客户端（token 自动刷新、默认文件夹选择、解析、创建/查询/删除任务、幂等）。
- 真实绿联 NAS（DX4600PRO，迅雷 3.23.7，UGOS 网关 + raw 入口）：容器作为**非特权**容器成功连接；`/api/status` 返回 `connected=true, logged_in=true`；真实搜索返回备用片源结果；真实追剧清单“查找新集”找到《庆余年 第二季》合集且未产生任何任务；通过应用和直连均验证了迅雷任务创建、速度读取、删除/清理；测试用合法 ISO 磁力（Debian、Linux Mint 等）确认了解析与速度上报链路。测试任务已全部清理。
- 前端端到端（Playwright）：首页搜索 → 下载 → 自动换源 → 完成 → 我的下载；手动追剧清单：加入不触发、查找只列剧集、点击下载才创建任务、完成后列表更新、移除、手机布局。
- HA 加载项选项解析（`share` 模式、管理员密码等）在模拟 `/data/options.json` 下验证通过；加载项 `config.yaml`、`repository.yaml`、`docker-compose.yml` YAML 校验通过。

**仍建议你实测确认的**：
- 真实电影在你这台绿联 NAS 上的下载速度与换源阈值（不同片源/运营商差异很大；默认 100 KB/s，可按需调整）。测试用 Linux 发行版种子在测试时速度偏低，未作为电影体验依据。
- HAOS 实机安装。

---

## 安全与合规

- 页面没有登录鉴权，设计为**家庭局域网**使用；不要把 8080 端口直接映射到公网。
- 迅雷账号密码只在 NAS 自己的迅雷里输入；`.env` 里的 `UGREEN_RAW_KEY` 只用于局域网 raw 入口，请勿提交或外传。
- 请仅搜索和下载你有权观看的内容（公有领域、已购买/授权、家庭自制等），遵守所在地法律法规和片源网站条款。
- 不要使用 `cnk3x/xunlei:latest` Docker Hub 镜像（见开头安全提醒）。

---

## 许可证

MIT，详见 [LICENSE](LICENSE)。
