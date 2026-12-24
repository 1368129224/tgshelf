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

### `/files` —— 下载目录

- 显示 `download_path` 下的目录树：目录优先、再按名称排序，列出大小与修改时间，底部给出
  当前目录的文件数与总大小。
- 目录可点进去，面包屑可回上级；点击文件名即下载（`Content-Disposition: attachment`，
  支持 `Range`，断点续传和拖动播放都能用）。
- 路径经过 `naming.SafeJoin` 校验：`../`、绝对路径、反斜杠、NUL、符号链接逃逸全部拒绝，
  面板读不到下载根目录以外的任何文件。
- 下载目录还不存在时（还没下载过任何东西）显示提示，不是报错页。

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
      - ./config/tgshelf_config.toml:/tgshelf_config.toml      # 去掉 :ro，面板才能写
      - ./data:/data
      - /mnt/zero/nsfw/download/tgshelf:/downloads
```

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
