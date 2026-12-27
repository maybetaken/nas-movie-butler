# Home Assistant OS 加载项（连接 NAS 上已有的迅雷）

这个目录是给 HAOS 用的加载项外壳，和根目录的 Dockerfile 同源，由 `scripts/sync-addon.sh` 同步源码。

容器只包含：

- `nas-movie-butler` 网页 / 搜索 / 测速换源 / 手动追剧清单
- 其他 NAS 模式下才会启动的回环 `xunlei-api` 适配层

不需要 `privileged`、不需要 `cap_add`，也不需要挂载下载目录；下载由 NAS 上已有的迅雷自己完成。

## 安装步骤

1. 在 HAOS 安装 Samba 或 SSH 加载项，把 `ha-addon/nas_movie_butler` 整个文件夹复制到 HAOS 的 `/addons/nas_movie_butler`。
2. Home Assistant → 设置 → 加载项 → 加载项商店 → 右上角 ⋮ → 检查更新。
3. 在“本地加载项”里找到“电影小管家”→ 安装。
4. 打开加载项“配置”页签，填写迅雷地址，然后启动。
5. 点击侧边栏“电影小管家”进入。

## 绿联 NAS（UGOS Pro 内置迅雷）

先按根目录 README 的“绿联内置迅雷接入”在 NAS 上一次性加好 raw nginx 入口并拿到 RAW_KEY，然后填写：

| 选项 | 填写内容 |
| --- | --- |
| `ugreen_base_url` | `http://<绿联NAS的IP>:9999/ugreen/v1/thunder` |
| `ugreen_raw_key` | NAS 上 `/root/thunder_raw_key` 里那串密钥 |
| `ugreen_pan_auth` | 留空（仅临时测试用，不配置 raw 入口时才填） |
| `xunlei_base_url` | 留空 |

## 其他 NAS（群晖式迅雷网页）

| 选项 | 填写内容 |
| --- | --- |
| `xunlei_base_url` | 例如 `http://192.168.1.50:2345` |
| `xunlei_username` / `xunlei_password` | 仅当迅雷页面本身有 HTTP Basic Auth 时填写 |
| `ugreen_base_url` | 留空 |

## 通用选项

| 选项 | 默认 | 说明 |
| --- | --- | --- |
| `xunlei_default_dir` | 空 | 迅雷内的保存目录；留空时绿联优先选“迅雷下载”文件夹，其他 NAS 选第一个可写目录 |
| `heima_base_url` | `https://heimaoo.top` | 黑马磁力当前地址 |
| `min_speed_kbps` | `100` | 测速最低速度（KB/s） |
| `speed_grace_seconds` | `50` | 创建任务后的观察期 |
| `slow_window_seconds` | `10` | 连续低速多久换源 |
| `max_attempts` | `5` | 每个下载最多尝试几个版本 |
| `xunlei_max_active_tasks` | `5` | 迅雷同时下载/等待任务上限；队列满时直接提示，不再误判为没速度 |

## 说明

- 家人页面：`http://HAOS_IP:8080`，或从 HA 侧边栏进入。
- 追剧清单完全手动：加入清单、查找新集、下载每一集都要点击按钮；没有任何后台定时器或自动下载。
- 登录态由 NAS 迅雷自己保存，本加载项不接触迅雷账号密码；重启只保留清单、下载记录和任务。
- `app/`、`third_party/xunlei-api/`、`docker/entrypoint.sh` 是从根目录同步来的副本；修改根目录后执行 `./scripts/sync-addon.sh`。
