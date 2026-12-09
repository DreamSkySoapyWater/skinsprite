[English](README-EN.md) | 简体中文

# SkinSprite Studio（自托管复刻）

把 Minecraft 皮肤 PNG 转换成小尺寸 2D 像素小人精灵图的自托管 HTTP 服务，是对闭源服务 sss.1m3.jp（SkinSprite Studio）的 clean-room 复刻。

> ⚠️ **这是一个高一牲用 AI 辅助开发（vibe coding）做的工具，处于早期开发中**
> 有任何问题、建议都欢迎提交 [Issues](https://github.com/DreamSkySoapyWater/skinsprite/issues)；
> 如果喜欢这个项目就 Star 一下喵 ⭐

> **当前状态：v1 已实现可用。** `go build ./...`、`go vet ./...`、
> `go test ./... -count=1` 全部通过，界面与 `/api/convert` 均可直接运行。
> 与原站仍有已知差异（`auto` 模型检测为近似、`view=left` 的侧面采样未实测），
> 见 [docs/parity.md](docs/parity.md)。

## 快速开始

需要 **Go 1.27 或更新版本**（`go.mod` 声明 `go 1.27`）。

```sh
go build ./...                 # 编译全部包
go run ./cmd/skinsprite        # 启动服务，默认监听 127.0.0.1:8080
```

然后浏览器打开 <http://localhost:8080/> 上传皮肤即可。

默认只绑定回环地址 `127.0.0.1:8080`，因为该端点**没有鉴权**。放在反向代理后面时要让服务
监听代理能到达的地址，例如 `go run ./cmd/skinsprite -addr 127.0.0.1:9000`，由 nginx 把外部
请求转发到该端口；不要把 `-addr` 直接设成 `0.0.0.0:8080` 暴露到公网。

请求体为 `multipart/form-data`，两个分片：`skin`（PNG 文件）与 `options`（JSON 字符串）。

```sh
curl -F 'skin=@skin.png;type=image/png' \
     -F 'options={"model":"auto","pose":"standing","view":"right","hatLayer":"outer",\
"background":{"mode":"transparent","color":"#F8F7F2"},"outline":0,"shading":100}' \
     http://localhost:8080/api/convert
```

`skin` 分片**不检查**声明的 `Content-Type`（发送 `application/octet-stream` 也接受）：
合法性由字节本身决定——签名、IHDR、CRC、64×64/128×128 信封全部校验。这是一个**与原站
不同**的有意偏差：原站要求显式 `Content-Type: image/png` 否则 400，而那个检查会拒绝
Go 标准库 `multipart.CreateFormFile` 发出的合法 PNG（它标 octet-stream）。

`options` 的九个字段是 `model`、`pose`、`view`、`hatLayer`、`background.mode`、
`background.color`、`outline`、`shading`、`outlineColor`；除 `background` 外的七个
字段参与渲染（背景由前端 Canvas 合成）。`outlineColor` 是 `"#rrggbb"` 形式的描边
颜色（大小写均可），缺省为实测默认色 `#121114`（rgb(18,17,20)），只在 `outline`>0
时影响像素。**原站要求它的八个字段全部存在**，缺任意一个即 400；
本服务对缺失字段取默认值，因此更宽松。

响应：`{"ok":true,"value":{"skin":{"width":64,"height":64,"detectedModel":"wide"},
"character":{"width":22,"height":32,"base64":"<PNG base64，不带 data: 前缀>"}}}`；
失败为 HTTP 400 加 `{"ok":false,"code":"<稳定码>","error":"<本地化文案>"}`。
`code`（如 `tooLarge`、`badSkin`）才是给程序判用的字段：`error` 随请求的
`Accept-Language` 变化，管理员还可整体覆盖，不要匹配它的文字。

## 功能

| 状态 | 项 |
|------|----|
| 已实现 | 64×64 / 128×128 皮肤解码（解码前做 IHDR 尺寸白名单，防解压炸弹） |
| 已实现 | 2D 表驱动精灵合成（每个盒子只画正面 + 一个侧面，最近邻采样，无抗锯齿） |
| 已实现 | 12% Rec.601 去饱和 + 逐面 AO 明度乘子 |
| 已实现 | 8 邻接 Chebyshev 描边（outline 0/1/2） |
| 已实现 | 姿态：standing / both-up / both-legs-up / one-up / crouching / head-only，六姿态采样表均按原站逐纹素实测（[docs/parity.md](docs/parity.md)） |
| 已实现 | `hatLayer`：off / flat / outer |
| 已实现 | `POST /api/convert`，multipart 响应，JSON + base64 PNG |
| 已实现 | 浏览器端预览与背景渲染（线上枚举是 `circle` / `solid` / `transparent`，没有 `square`） |
| 已实现 | 界面四语：简体中文 / 繁體中文 / English / 日本語；管理员可用 `-i18n-dir` 替换全部文案与品牌（[docs/i18n.md](docs/i18n.md)） |
| — | 64×32 legacy 皮肤：**v1 不支持**，线上原站也拒绝，见 [docs/parity.md](docs/parity.md) |

`model=auto`（slim/wide 自动判定）为**近似实现**：按 slim 专用空区的 alpha 测试加「全透明→slim」兜底，
与原站阈值不完全一致。

依赖：**只用 Go 标准库**，无第三方模块。

## 许可证

[MIT](LICENSE) © 2026 DreamSkySoapyWater

本项目为独立实现，不包含任何 Mojang 素材，也不含任何现有皮肤渲染器的代码。
