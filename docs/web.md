# Web 管理面板

tgshelf 自带一个轻量管理面板，用来**在浏览器里改配置**和**浏览下载目录**。
它只用 Go 标准库（`net/http` + `html/template`，模板编译进二进制），不加任何第三方依赖，
也不需要前端构建步骤。

## 启动方式

两种模式，都读同一个 `-config` 指定的配置文件：

| 模式 | 命令 | 说明 |
|---|---|---|
| 面板 + bot | `tgshelf -web` | 与 bot 在同一个进程里后台运行面板，改完配置仍需重启进程生效 |
| 只有面板 | `tgshelf -web-only` | 不启动 bot、不抢 session 锁、**不校验配置**（配置坏了也能启动，正是用来修它的） |

```bash
# 本机试一下（默认只监听回环地址，无鉴权）
./tgshelf -config tgshelf_config.toml -web-only
# 打开 http://127.0.0.1:8099

# 容器里与 bot 一起跑（compose 里加 command）
#   command: ["-config", "/tgshelf_config.toml", "-web", "-web-addr", "0.0.0.0:8099", "-web-password", "******"]
```

## 命令行参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-web` | 关 | 与 bot 同时启用面板（bot 照常运行） |
| `-web-only` | 关 | 只运行面板，不启动 bot；不能与 `-login`/`-resolve`/`-download`/`-sessions`/`-health` 混用 |
| `-web-addr` | `127.0.0.1:8099` | 监听地址；环境变量 `TGSHELF_WEB_ADDR` |
| `-web-user` | `admin` | HTTP Basic Auth 用户名（仅在设置了密码时生效） |
| `-web-password` | 空（不鉴权） | HTTP Basic Auth 密码；环境变量 `TGSHELF_WEB_PASSWORD` |
| `-web-download` | 空（用配置里的 `download_path`） | 面板浏览的目录；环境变量 `TGSHELF_WEB_DOWNLOAD` |

> **安全提醒**：不设 `-web-password` 时面板没有任何鉴权，且配置页面**明文显示** `bot_token`
> 与 `api_hash`。默认监听 `127.0.0.1` 就是为了这个原因。要放到容器里或经反代暴露时，
> 请务必设置 `-web-password`，并在反代上加 TLS。

## 页面

### `/config` —— 配置

- 表单按 TOML 结构分组：顶层 / `[telegram]` / `[bot]` / `[download]`。
- 列表字段（`tags`、`include`、`exclude`、`kinds`、`allowed_user_ids`、`admin_user_ids`）
  用多行文本框，**每行一个**，也接受逗号分隔。
- 保存时先跑 `Config.Validate()`：校验不过就停在表单上并列出每条错误，**不会写文件**。
- 写回是**原地改值**，不是整文件重生成：
  - 注释、空行、键顺序、未知键全部保留；
  - 值没变的行一个字节都不动（不会出现"只改了一项却整文件 diff"的情况）；
  - 多行数组会被压成一行，同行尾注释保留；
  - 文件里缺失的键会补到它自己的 `[section]` 里。
- 保存后**必须重启 tgshelf**（`docker compose restart tgshelf`）才会生效：进程启动时读一次配置，
  运行期不再重读。

### `/files` —— 文件工作区（列表 + 播放器 + 整理）

一页三块（宽屏）：

```
┌──────────────┬────────────────────────────────┐
│ 面包屑        │ 文件名 · 大小 · 修改时间        │
│ 搜索 / 排序   │ 速度 · 循环 · 全屏 · 下载       │
│ 文件列表      │        视频 / 音频播放器        │
│ （当前目录）  │                                │
│ 大小 · ⬇      ├────────────────────────────────┤
│              │ ★★★★★  tag  名字  [整理]       │ ← 右下角
│              │ → 实时预览 · 目标目录           │
└──────────────┴────────────────────────────────┘
```

交互：

- 点文件名即**在右侧播放**（`/files/raw`，不刷新页面），右下角表单同时被预填成这个文件的
  tag / 名字，并**实时预览**最终文件名（按 `[organize] template` 渲染，原扩展名自动补上）。
- 星级是 5 颗可点的星星（radio 实现，**没有 JS 也能用**）；上次选的星级会被记住。
- **整理完自动跳到下一个文件**并继续播放，适合连续审片；**播放结束后停住，不自动切下一个**
  （要连着看用 `↑` `↓` 手动切），点「循环」则单文件循环。
- 不能内嵌播放的文件点名字不会播放（右侧提示），但照样能选中、改名整理，或点「下载」。
- 浏览器解码失败时右侧提示「浏览器无法解码这个文件」并给出下载入口。
- 列表与播放器之间的分隔条可以拖动调宽，宽度会记住。
- 目录仍可点进去，面包屑可回上级；窄屏（< 900px）自动变成上下列布局。
- 右上角 🌙 / ☀️ 切换深色 / 浅色主题（默认跟随系统，选择会记住）。

快捷键（焦点不在输入框时）：

| 按键 | 作用 |
|---|---|
| `↑` `↓` 或 `k` `j` | 上 / 下一个文件（自动播放） |
| `空格` | 播放 / 暂停 |
| `1`–`5` | 设置星级 |
| `f` | 全屏 |
| `/` | 聚焦搜索框（`Esc` 清空并退出） |
| `Ctrl`+`Enter` | 在输入框里直接提交整理 |

列表行为：

- 每行最左边是**多选框**，顶部有「全选」；选中后列表头下方出现批量栏：
  `已选 N` · **整理所选**（按下方选的目标目录批量整理）· **标记已看** · **标记未看**。
- 每行末尾有 **未看 / 已看** 两个标签，当前状态高亮（已看为绿色）；点一下即改，
  **只要播放过（媒体真正开始播放）就会自动标为已看**。
- 行内会显示该文件已保存的星级；星级、已看状态**都存在服务端**（见下方「评分与已看状态」），
  换设备、换浏览器不会丢。
- 搜索框按 **文件名 / 派生标题 / tag** 实时过滤；排序可切换 名称 / 大小 ↓ / 最新 / 最早 / 评分
  （过滤与排序都在浏览器里做，不重新请求）。
- 文件名下面第二行是去掉 `<频道ID>_<消息ID>_<文件ID>_` 前缀后的标题，方便在满屏 ID 的目录里
  扫读；派生不出标题时（`未命名`）不显示这一行。
- 显示 `download_path` 下的目录树：目录优先、再按名称排序，列出大小与修改时间，顶部给出
  当前目录的文件数与总大小。
- 目录可点进去，面包屑可回上级；行尾的 ⬇ 是下载（`Content-Disposition: attachment`，
  支持 `Range`，断点续传和拖动播放都能用）。
- 路径经过 `naming.SafeJoin` 校验：`../`、绝对路径、反斜杠、NUL、符号链接逃逸全部拒绝，
  面板读不到下载根目录以外的任何文件。
- 下载目录还不存在时（还没下载过任何东西）显示提示，不是报错页。

### `/files/play` —— 独立播放页（列表的降级入口）

视频/音频文件点名字（或行尾的「▶ 播放」）进入播放页：

- 视频用 `<video>`，音频用 `<audio>`，流走 `/files/raw`（`Content-Disposition: inline` +
  精确 MIME + `Range`，所以拖动进度条和断点续播都可用）。
- 能识别的容器：视频 `mp4 / m4v / webm / mov / mkv / ts`，音频 `mp3 / m4a / aac / ogg /
  oga / opus / flac / wav`。其它文件没有播放按钮，直接是下载链接。
- 浏览器只认常见编码：mp4（h264/aac）和 webm 最稳；mkv/avi 之类可能只有声音或黑屏，播放页
  底部有「下载原文件」的提示和按钮。

### `/files/organize` —— 整理（重命名 + 移动到整理目录）

`/files` 右下角的表单直接 POST 到这里；单独打开这个地址也会得到一个预填好的表单
（同样带星级控件和实时预览）：

| 字段 | 预填值 | 说明 |
|---|---|---|
| 星级 | `4` | 1–5 颗星（radio 实现，无 JS 也能选），写进文件名最前面 |
| tag | 文件所在的标签目录名（`video` / `music` / …，根目录时是 `未分类`） | 分类标签，例如 `抄底` |
| 名字 | 原文件名去掉 `<频道ID>_<消息ID>_<文件ID>_` 前缀、去掉扩展名 | 标题，例如 `美女逛超市` |

提交后文件被**重命名并移动**到 `[organize] path` 指定的目录（默认 `./organized`，容器内即
`/organized`）：

```
下载根/video/-1001863711228_48_6138715775020678104.mp4
        → 整理根/4星-抄底-美女逛超市.mp4
```

规则要点：

- 文件名由 `[organize] template` 渲染，默认 `{{ .Stars }}星-{{ .Tag }}-{{ .Name }}`，原扩展名
  自动保留（模板里已经带了同名扩展名时不会重复加）。
- 星级、tag、名字都会过 `naming.Sanitize`，模板输出还会再过一遍，所以 tag/名字里写 `../`
  或 `/` 不会创建目录层级、更不会跑出整理目录。
- 目标已存在同名文件时不覆盖，自动避让为 `4星-抄底-美女逛超市 (1).mp4`。
- 源文件路径同样走 `naming.SafeJoin`，`?path=../../etc/passwd` 这类请求会被拒绝。
- 同一文件系统内是 `rename`；跨文件系统（整理目录挂在别的盘）时自动退化为「复制 + 删除源文件」，
  复制用 `O_EXCL`，不会覆盖已存在的目标。
- 权限与下载内核保持一致：文件 `0600`，新建目录 `0700`。
- 整理后文件就不在下载目录里了，`/files` 立刻看不到它（在整理目录里）。

**整理目录必须挂载进容器**（否则文件会落到容器内的 `/organized`，容器重建就没了）：

```yaml
    volumes:
      - /mnt/zero/nsfw/download/tgshelf-organized:/organized
```

### 评分与已看状态（存在服务端）

面板把每个文件的**星级**和**是否看过**记在配置文件同目录的 `panel_state.json` 里
（原子写，`0600`），按「相对下载根目录的路径」做键：

```json
{
  "version": 1,
  "files": {
    "tags/走光/clip.mp4": { "stars": 4, "watched": true, "watched_at": 1798162306, "rated_at": 1798162307 }
  }
}
```

- 每次修改都是「先读盘 → 改 → 写回」，所以线上容器和调试容器共用同一个配置目录时不会互相覆盖。
- 文件被**整理走或删除**后，它的条目会自动清掉；星级清零、取消已看也会把条目删掉。
- 批量整理时用的是**服务端已保存的星级**（没评过按 4 星算），所以「先打分再批量整理」的结果
  和逐个整理一致。
- 这个文件不含任何密钥，但和配置在同一个挂载里，注意别把它提交进仓库。

相关接口（都返回 JSON）：

| 方法 + 路径 | 参数 | 作用 |
|---|---|---|
| `POST /files/rate` | `path`（可重复）、`stars`（0–5，0 = 清除） | 保存评分 |
| `POST /files/watched` | `path`（可重复）、`watched`（1/0） | 标记已看 / 未看 |
| `POST /files/organize-batch` | `path`（可重复）、`target_subdir`、`suffix` | 批量整理所选文件 |
| `POST /files/organize-watched` | `dir`（可空）、`target_subdir`、`suffix` | 把该目录下**已看过的视频**整理掉 |
| `POST /files/organize-root` | `path` | 改写配置里的 `[organize] path`（保留注释） |
| `GET /files/targets` | — | 整理根目录下的子目录列表 |
| `POST /files/targets` | `dir` | 在整理根目录下新建子目录并记进配置 |
| `GET /files/check` | `name`、`dir` | 目标目录里是否已有同名文件 |

### `/m` —— 手机版（可安装的 PWA）

`/m` 是给手机用的极简客户端，只做三件事：**播放、打分、整理已看过的视频**。

- 点文件即在上方播放器里播放；只要播放过就自动标记为**已看**。
- 播放器下方 5 颗大星星点一下就评分，立即存服务端。
- **已看**按钮（在「整理已观看视频」左边）：手动把当前选中的文件标记为已看。
- **整理已观看视频**按钮：把当前目录里已看过的视频整理到选定的目标子目录
  （名字用保存的星级 + tag + 原标题），整理完的文件直接从列表里消失。
- **设置整理目标路径**：可以改整理根目录（写回配置）与目标子目录（可直接新建）。
- 顶部有面包屑和「桌面版」链接，手机上想用完整功能可以跳回 `/files`。

安装成 App 需要 **HTTPS**（Service Worker 只在安全上下文运行）：

- `GET /manifest.webmanifest`、`GET /sw.js`、`GET /icons/{192,512,maskable-512,180}.png`
  这几个静态资源**不挂 Basic Auth**（浏览器取它们时不会带页面里的凭据，挂了就装不了）。
- 图标是运行时用 `image/png` 画出来的，仓库里不带二进制资源。
- Service Worker 只缓存 manifest 和图标；**页面、媒体和接口一律走网络**，避免缓存把片库撑爆
  或返回过期列表。
- 局域网明文 HTTP（`http://192.168.x.x:8099`）下页面照常能用，只是**装不了**；
  想要图标就用 Tailscale / Caddy + 证书把面板放到 HTTPS 上，再用浏览器「添加到主屏幕」。

## 在 Docker 部署里启用

配置在容器里是只读挂载的（`./config/tgshelf_config.toml:/tgshelf_config.toml:ro`），
面板要写配置就得改成可写：

```yaml
services:
  tgshelf:
    image: ghcr.io/1368129224/tgshelf:prerelease
    command: ["-config", "/tgshelf_config.toml", "-web", "-web-addr", "0.0.0.0:8099"]
    environment:
      - TGSHELF_CONFIG=/tgshelf_config.toml
      - TGSHELF_WEB_PASSWORD=change-me
    ports:
      - "127.0.0.1:8099:8099"        # 只绑宿主机回环，外部访问走反代
    volumes:
      - ./config:/config                                        # 整目录挂载，面板才能原子写回
      - ./data:/config/data                                     # session / state / 日志
      - /mnt/zero/nsfw/download/tgshelf:/downloads
      - /mnt/zero/nsfw/download/tgshelf-organized:/organized    # 整理目录，也要挂进来
```

（这里用的是整目录挂载 `./config:/config`：面板保存时要在配置文件同目录建临时文件做原子替换，
只挂单个文件的话临时文件会落到容器根 `/`，uid 1000 写不进去，保存必失败。配置里
`session = "data/session.json"` 是相对配置文件目录解析的，所以 data 挂在 `/config/data`。）

注意容器以 uid `65532` 运行，配置文件与它所在目录要对它可写
（`sudo chown 65532:65532 config/tgshelf_config.toml`）。

只想在宿主机上用面板（容器里的 bot 不动）时，用 `-web-only` 并显式指定下载目录：

```bash
./tgshelf -web-only \
  -config /home/zooter/docker-config/tgshelf/config/tgshelf_config.toml \
  -web-download /mnt/zero/nsfw/download/tgshelf \
  -web-addr 127.0.0.1:8099
```

`-web-download` 之所以必要：配置里的 `download_path` 是容器内路径（`/downloads` 或相对
容器工作目录 `/` 的 `./downloads`），宿主机上并不存在那个路径。
