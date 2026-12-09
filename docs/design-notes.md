[English](design-notes-EN.md) | 简体中文

# 设计笔记与实测数据

> 本文件记录实现过程中实测出来的常量与踩过的坑。
> 数值都是在真实运行中量出来的，不是估算。

## 已核实的硬事实（2026-11-28 实测）
> **2026-11-28 复核更正**：以下三条曾被写错，现已由直连 oracle 复测推翻，以本节为准。
> 1. 画布尺寸 **不是** 只由 `hatLayer` 决定，还取决于**头部 overlay 是否有不透明像素**（见下）。
> 2. `view=left` **不是** 成品图水平镜像，而是**换采另一侧侧面贴图**（见下）。
> 3. `auto` 检测规则已确认是「四块 slim 专用空区的 alpha 测试」，但服务端阈值行为与标准实现不完全一致（见下）。

- 接口：`POST /api/convert`，`multipart/form-data`，字段 `skin`(文件) + `options`(JSON 字符串)。
  **`skin` 分片必须带 `Content-Type: image/png`**，否则服务端报 `PNG形式のスキンを選んでください。`
  （Go 的 `CreateFormFile` 只给 `application/octet-stream`，会踩这个坑；要用 `CreatePart` 手工设头。）
- 响应：`{ok:true,value:{skin:{width,height,detectedModel},character:{width,height,base64}}}`；错误 `{ok:false,error:"日文"}` HTTP 400。
- **只接受 64×64 和 128×128**；64×32 legacy 被拒绝（文案 `64×64または128×128のスキンに対応しています。`）。128×128 实测可用。
- **画布规则（更正）**：`standing` 下基础 22×32；仅当 `hatLayer=outer` **且头部 overlay 存在 alpha>0 的像素**时才是 24×33。
  头部 overlay 全透明时 `outer` 与 `off`/`flat` 输出**完全等价**（22×32）。outline 每级四边各 +1px。
  - 实测矩阵（standing）：off/flat/outer-empty = 22×32；outer-with-hat = 24×33；outer-empty+outline2 = 26×36；outer-with-hat+outline2 = 28×37。
  - 其它姿态（outline=0，hat 空/满同尺寸）：both-up 28×32、both-legs-up 28×30、one-up 28×32、crouching 28×28、head-only 22×16。
    注意 `head-only` 实测为 22×16（不是 24×17）。
- **背景服务端忽略**：transparent / circle / solid 三者返回**逐字节相同**的 PNG（已用 sha256 复测）。
  `background.mode="square"` 是**无效值**，返回 `変換設定が正しくありません。` —— 线上枚举只有 circle/solid/transparent。
- **pose 线上枚举**：standing / both-up / both-legs-up / one-up / crouching / head-only。
  `both-arms-up`、`one-arm-up` 会返回 `変換設定が正しくありません。`（HTTP 400）。
- 头部按 2× 放大（big-head chibi），躯干/四肢约 1.25×，侧面深度约 0.75× —— 不是 1 贴图像素 = 1 输出像素。
- **`view=left` 语义（更正）**：不是镜像成品图。实测把 head.right(UV 0,8) 涂绿、head.left(UV 16,8) 涂黄：
  `view=right` 输出左侧列是绿（right 面），`view=left` 输出左侧列是灰（front）、右侧列是黄（left 面）。
  即相机换到另一侧，**采样另一张侧面贴图**。凡是有左右不对称侧面贴图的皮肤，做镜像合成会得到错误结果。
- **`auto` 检测**：确认是四块 slim 专用空区的 alpha 测试，但**服务端阈值与 skinview-utils 不完全一致**
  （我清空全部四块空区后仍返回 wide）。真实皮肤实测：Alex→slim、Steve→wide，方向正确。
  结论：实现时按 skinview-utils 的四区规则 + 全透明→slim 兜底，并在 README 注明 auto 为近似。

## 2D 合成数学（2026-11-28 实测；详见 [sprite-compositing-math.md](sprite-compositing-math.md)）
> **复核更正**：采样公式 `floor((d+0.5)*S/D)` 与实测不符，见下方「已知错误」。
- **每个盒子只画「正面 + 一个侧面」两个面**，其余 4 面永不出现；无 z-buffer、无法线。
- **采样是逐目标像素的中心点最近邻**，**无抗锯齿**（实测 1px 条纹输出仍纯 0/255）。
  **但具体索引表必须逐面实测，不能从 `floor((d+0.5)*S/D)` 推**：实测 rLeg.front(12→6) 的
  目标 y26..31 采到的源灰阶是 20/40/140/140/200/240（即源行 0,1,6,6,9,11），
  公式给出的是 1,3,5,7,9,11 —— **不符**。要么抓 fixture 反解，要么逐面标定。
- 上色前有一步 **12% 去饱和**（Rec.601 luma，`0.88*C + 0.12*Y`）—— 11 组实测色误差为 0。灰阶不变。
- **shading = 逐面 AO 乘子**，不是全局变暗：front 恒 1.000，各右侧面 0.780，左腿面 0.922；
  曲线 `mult(s) = 1 - 0.0022*s`（实测 s=0/25/50/75/100 → 1.00/0.95/0.89/0.84/0.78）。
  注意：lLeg 的 0.922 实测是 **far leg 角色**（随 view 切换左右），不是绑定在「左腿」这个部位上。
- **outline = 8 邻接（Chebyshev）膨胀**，只描外轮廓不描内部接缝。
  颜色默认实测 **rgb(18,17,20)**（文档旧版写 18,17,17，蓝色通道差 3，复核复现为 20），
  可用 `options.outlineColor`（`"#rrggbb"`，大小写均可）覆盖，不传即保持该默认色。四边各 +1px/级。
- `hatLayer` **只控制头部第二层**；躯干/手臂/腿的第二层（夹克/袖子/裤子）**始终绘制**。
  outer 仅在头部 overlay 有内容时才外扩（见上文画布规则）。
- `auto` 检测未完全破解：仅确认**全透明 → slim**，列启发式未复现，实现时需注明。

## 上游只读参考（许可证已核实）
- `mineatar-io/skin-render` — MIT，Go，库本体仅用标准库。风格是等轴测，不是本项目的正面精灵。
- `bs-community/skinview3d` — MIT，three.js 3D 查看器。
- 禁止拷贝：`tr7zw/3d-Skin-Layers`（非商业限制许可）、`supermamie/php-Minecraft-3D-skin` 与 `daidr/minecraft-skin-renderer`（无许可证）。
- 原站 `sss.1m3.jp` 闭源、无 robots.txt、无 terms 页，footer 声明 ALL RIGHTS RESERVED —— 只能当黑盒 oracle。
## 部署足迹（2026-11-28 本机复核，Go 1.27.4 → linux/amd64，WSL2 Debian kernel 6.18）
> 本机 WSL2 是 20 核共享；下表是**单核 taskset 固定**后的实测，VPS 上按 1.5-2.5× 保守折算。

| 项 | 实测值 |
|----|--------|
| 二进制（含 net/http + image/png + json + base64 + 池化编码器） | **6.58 MiB**（6,897,824 B）；arm64 6.06 MiB |
| gzip -9 | **2.75 MiB**（2,882,387 B） |
| 静态链接 | `readelf -d` 无 dynamic section；`ldd` = not a dynamic executable |
| 空闲 RSS | **2.9-6.5 MB**（取决于是否已处理过请求） |
| 满载 RSS（c=8，单核） | **9.2-11.7 MB** |
| 冷启动（exec → 首个 200） | **14-21 ms**（二进制在本地 ext4；在 /mnt 9p 上会到 90-300 ms） |
| 单核吞吐（每请求都真解码+合成+编码） | **≈2.3-2.4k rps**，p50 ≈ 0.79 ms |
| 单核吞吐（皮肤常驻、只合成+编码） | **≈5.2k rps**，p50 ≈ 0.5 ms |
| cgroup 份额折算 | 1/1 核 1979 rps、1/2 核 932、1/4 核 439、1/8 核 218 —— **吞吐几乎与 CPU 份额线性** |

**结论**：单核 ~2.3k rps 是真实上界（含解码）。1 GB VPS 极其宽裕；256 MB 也够。共享型 VPS 的 CPU 配额才是约束，不是内存。

## 四个必须避开的坑（2026-11-28 复核）
1. **`skin` 分片必须是 `Content-Type: image/png`**，否则服务端 400 `PNG形式のスキンを選んでください。`。
2. **`png.Decode` 会按 IHDR 声明的尺寸先分配**：71 字节的 PNG 声明 5000×5000 实测分配 95.5 MB；65535×65535 会到 16 GB。
   必须在 `png.Decode` 之前用 `png.DecodeConfig` + 自己的 {64,64}/{128,128} 白名单拒绝。
3. **`png.Decode` 返回类型随 color type 变**：ct=3 → `*image.Paletted`（实测）。裸断言 `*image.NRGBA` 会 panic。
4. **`GOMEMLIMIT` 不是硬上限**：它只是 GC 目标，无法阻止单次大分配越过 MemoryMax。真正的防线是上面的尺寸白名单。

## PNG 热路径工程（补充实测；Xeon E5-2690 v2，共享/有负载，绝对值偏保守，比例关系可信）

### (a) 解码器必须支持什么
- **真实皮肤上传 = 只可能是 ct=6 (RGBA) 或 ct=2 (RGB)，bit depth 8，无交错**。Go 编码器对全不透明图自动选 ct=2，含任何 alpha<255 的像素则选 ct=6。
- Go `image/png` 全支持：bd 1/2/4/8/16 × ct 0/2/3/4/6 + tRNS（含 ct=0/2 的 colour-key）+ Adam7 交错 + 16-bit。全部实测 `Decode` 返回 nil error。
- 解出来类型随内容变：**ct=2 且全不透明 → `*image.RGBA`；有任何透明 → `*image.NRGBA`**；ct=3 → `*image.Paletted`；ct=0 → `*image.Gray`。做类型断言必须 switch 全部，不能硬转 `*image.NRGBA`（我第一版就 panic 在这）。
- 最省事的正确做法：**直接读 `Pix`**（RGBA/NRGBA 两者 Pix 都是 4 B/px、行序排列），`Stride` 用返回值的。ct=3 要经 `Palette` 展开。
- 交错的建议**直接拒绝**（`il != 0` 报错）：真实皮肤工具不产 Adam7，支持它要 7 趟 + 额外 `image.NewRGBA` + 逐像素 merge，纯亏。

### (b) 垃圾输入必须在分配前拒绝（已实测复现）
- **68 字节的 PNG 能让 Go 解码器分配 16 GB**：IHDR 写 65535×65535 + 一个 11 字节 IDAT → `png.Decode` 先分配 `65535*65535*4 = 16 GB` 才去读像素，然后报 `not enough pixel data`。5000×5000 是 95 MB / 43 ms。
- `png.DecodeConfig` 只读 IHDR，**~500 ns，不做任何像素分配**，且不做维度上限检查（返回 65535×65535 无错）。
- 正确顺序：`len(body)` 上限 → 自解析 IHDR（或 DecodeConfig）→ **自己判 `w,h ∈ {64,64}/{64,32}/{128,128}` 且 `bd==8 && il==0`** → 才分配。Go 的 `png.Decode` 没有 `png_set_user_limits` 等价物。
- 自己解析 chunk 只需 ~120 ns（比 DecodeConfig 还快），且能在 IHDR 处就 return，不必扫完全部 chunk。
- 其它候选拒绝：单 chunk 长度 > 剩余字节（整数溢出在 `off+12+l` 处要防）、IDAT 累计 > 16 MB、chunk CRC 不匹配。
- **CRC 校验成本 1.1 µs**（2682 B 的皮肤）vs 不校验 0.13 µs。对不可信输入这 1 µs 值得付；也可只校验 IHDR+IDAT。

### (c) 编码：最大的一笔性能账（本维度的核心结论）
> **2026-11-28 复核更正**：把 8-12 倍提速归因于「固定 filter」是错的。2×2 实测（24×33 RGBA，zlib lvl1）：
> 不池化+固定up 197.7 µs / 不池化+none 197.7 µs / stdlib BestSpeed 259.6 µs；
> **池化+固定up 35.2 µs** / 池化+none 39.1 µs / **stdlib BestSpeed+BufferPool 71.6 µs**。
> **杠杆是池化 zlib 状态，不是 filter 选择**；filter=Up 只额外省体积（527 B vs none 1438 B，快 10%）。
> 直接上 `png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: <EncryptorBufferPool>}` 就有 3.6×，
> 自写 chunk 再快 2×，但要自己承担 premultiplied alpha 风险（务必用 `*image.NRGBA` 或平坦 RGBA 字节，别读 `*image.RGBA.Pix`）。
- Go `png.Encode` 默认对**每一行都试全部 5 种 filter** 再取 sum-of-abs 最小的（见 `writer.go` `filter()`），这是 24×33 精灵图 ~250-400 µs 的主要来源之一。
- **固定 filter=Up(2) + `zlib.BestSpeed` 实测 35 µs（池化）/ 198 µs（不池化），且体积最小**。
- filter 体积实测（24×33 RGBA，zlib lvl1）：**none 1438 B / up 527 B**；up 是正确默认。
- zlib level：lvl1 28 µs / 384 B；lvl6 55 µs / 407 B；lvl9 172 µs / 332 B。**lvl1 是甜点**。
- **调色板（ct=3）不值得**：24×33 只有 792 像素，颜色数天然少，up+RGB 已够小。
- 不透明精灵用 **ct=2 (RGB) 而非 ct=6 (RGBA)**：实测只小 3%，收益很小。
- **零分配编码可行**：用平 `[]byte` + 自实现 `io.Writer`，实测 3 allocs/req。

### (d) 分配策略
- 单请求满配工作集：scan 16448 B + rgba 16384 B + dst 3168 B + idat 8192 B + enc 4096 B ≈ **48 KB 平坦缓冲**，加上 flate reader 的 ~32 KB window、zlib writer 的 ~300 KB 内部状态。
- **`sync.Pool` 复用 `*flate.Reader`（`flate.Resetter`）和 `*zlib.Writer`（`Reset`）是关键**：`zlib.NewReader` 每次 9.7 µs，复用 `Reset` 只 0.33 µs。`png.Decode` 每次都新建，这就是它慢的原因之一。
- 全池化后实测 **7 allocs/req / 1458 B**；再消掉 encode 的 `bytes.Buffer` 后 **0 allocs / 8 B**。
- 一个池化 worker 常驻 ~380 KB；按并发数线性。8 并发 ≈ 3 MB，可接受。

### (e) 缓存
- 命中路径成本：`fnv64a(skin+params)` key 983 ns + `map[[16]byte]` 查 28 ns + `base64.AppendEncode` 1074 ns ≈ **2.1 µs**。**不缓存时 ~60-170 µs**，即缓存命中快 30-80 倍。
- **sha256 做 key 是错的**：2700 B 要 20 µs，比 fnv 的 1 µs 贵 20 倍，且缓存命中的全部意义就是省这 20 µs。
- 内存：LRU 每条约 **1407 B**（1200 B payload + ~207 B map/node 开销）。4096 条 ≈ 5.8 MB，超出 256 MB VPS 的"极低占用"目标太多。**建议上限 512-1024 条（0.7-1.4 MB）**，或按字节预算。
- **结论：缓存值得做，但必须是可选、有界、默认小的**。单用户重复调参（改 pose/shading 再返回）命中率极高，此时收益 30 倍；纯 API 流量命中率低，就不该为它付内存。缓存 key = hash(皮肤字节) + 全部 7 个参数（用 `view/pose/hat/bg/outline/shading/model` 的定长编码，别拼字符串）。
- HTTP 层也可以只靠 `Cache-Control: immutable` + ETag（= 同一个 key），把缓存推给浏览器/CDN，服务端零内存。**这是更符合"极低占用"的答案**。

### (f) 并发
- 单请求 ~170 µs（典型皮肤）/ ~60 µs（低熵皮肤）在 1 核上是 5900 / 16000 req/s。**这个量级下进程内并行是负收益**：Go 的 goroutine 调度 + 跨核 cache 迁移成本与 170 µs 的工作量同阶。
- 实测 4 worker 对 ~170 µs 的 job 有 3.45x（受本机 20 核共享影响，实际 VPS 1-2 vCPU 会更低）。**结论：不要自己做 worker pool / 分片 / 把一帧拆给多核**。一个请求一个 goroutine，让 Go runtime 自己调度就是最优。
- **真正该并行的是"多个请求之间"**，不是"一个请求内部"。瓶颈在 zlib 状态机（单线程串行），拆不开。
- 对 1 vCPU VPS：单进程单线程即可跑满；对多 vCPU：`GOMAXPROCS` 默认即最优。
- 池化对象跨 goroutine 复用时 `sync.Pool` 会在 GC 时清空——`GOGC` 调高（100→200）减少 GC 频次可让池更有效，代价是内存。`GOMAXPROCS` 不需要动。

### 参考数字（Xeon E5-2690 v2 @3.0GHz，共享/有负载；1 vCPU VPS 上预计慢 1.5-2.5×）
| 皮肤熵 | png 大小 | inflate | unfilter | composite | encode | 合计 |
|---|---|---|---|---|---|---|
| 平涂 16 色 | 208 B | 8 µs | 27 µs | 4 µs | 18 µs | **~60 µs** |
| 典型手绘 40 色 | 1713 B | 49 µs | 58 µs | 4 µs | 42 µs | **~168 µs** |
| 照片级 | 3251 B | 103 µs | 71 µs | 4 µs | 47 µs | **~215 µs** |

对照：stdlib `png.Decode` 单次 150-280 µs，stdlib `png.Encode(BestSpeed)` 单次 140-310 µs。我们的 decode 与 stdlib 同量级（**手写解码器没有比 stdlib 快**——stdlib 已经很快，`filterPaeth` 还做了 channel-split ILP 优化）；真正的胜利全在 **encode 的 8-12 倍** 和 **零分配**。

部署实测（Windows，Go 1.27.4，stdlib only）：空闲 WorkingSet **7.0 MB** / 3000 请求后 **25 MB**（`GOGC=50` 时 20 MB，`GOMEMLIMIT` 生效）；cold start 到首个响应 **~1.1 ms**；`-ldflags="-s -w"` 的 linux/amd64 二进制 **7.3 MB**（纯 net/http 最小 6.6 MB，image/png 贡献 1.66 MB）。

### 写代码时最容易踩的三个坑（我实测踩过）
1. **Paeth 重建必须把 `prev` 首行当全零行**，不能 `if y > 0` 跳过——否则 filter 3/4 的第 0 行左邻居链断掉，整行错。会静默毁掉每张皮肤的第一行。
2. **channel-split Paeth 的 `a` 保存的是"重建后的当前值"**（`a += cur[j]; a &= 0xff`），不是预测值本身。照抄 spec 伪代码写成"预测值"会全错。Go stdlib 的 `filterPaeth` 是正确参考实现。
3. Go 解码器返回类型随内容变（RGBA/NRGBA/Paletted/Gray），别假设只有一个。

### 许可证结论
- Go 标准库 = BSD-3-Clause（`/usr/local/go/LICENSE`，Copyright 2009 The Go Authors）。`compress/flate`、`compress/zlib`、`image/png` 全在标准库内，**零第三方依赖、零许可证审查负担**——这是选 Go 的决定性理由（PROJECT-RULES 4.3）。
- `github.com/klauspost/compress` = BSD-3-Clause + Apache-2.0 混合（`LICENSE` 里 `gzhttp/*`、`snappy/*` 等子目录另有 Apache 条款），实测其 flate 只比 stdlib 快 **1.19x**，decode 整体只要 1.13x。**不值得为 13% 引入一个需要审查许可证和维护状态的依赖**。

## 技术栈复核结论（2026-11-28）
- **栈已定：Go 1.27.4，标准库 only**（net/http + image/png + encoding/json + encoding/base64）。
  交叉编译 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w"`，
  产物 6.58 MiB（arm64 6.06 MiB），gzip 2.75 MiB，真静态（无 dynamic section）。
- **足迹已实测**：空闲 RSS 2.9–6.5 MB，满载 9.2–11.7 MB，冷启动 14–21 ms，
  单核 ≈2,300 rps（每请求真解码+合成+编码），p50 ≈0.79 ms。1 GB VPS 极度宽裕。
- **性能杠杆排序**：① 池化 zlib 状态（5.6×）② filter=Up 省体积（2.7×，只快 10%）
  ③ 缓存命中（30–80×）。**不要把 8-12× 归因给 filter 选择**（旧文档的错误归因已更正）。
- **渲染仍是 2D 表驱动合成器**，不是 3D。但表里要编码：每部位缩放、一个可见侧面、
  12% 去饱和、逐面 AO 乘子、8 邻接描边；合成+后处理约占总 CPU 12–18%，不是 0.4%。
- **不要在 `png.Decode` 之前省略 IHDR 白名单**：71 字节可触发 16 GB 分配（已复现）。

## 终审实测复核（2026-11-28）
> 下面是同一台机器、同一颗 pinned core 上复测的数据。凡与上文冲突，以本节为准。

### 技术栈最终裁决：**Go 1.27 标准库，单静态二进制**
C 栈在纸面数字上更好（149 KB vs 6.87 MB），但**实测发现 C 原型根本没读上传体**：
同一 C 服务对 `red.png` 与 `blue.png` 返回**逐字节相同**的 base64（md5 一致、skin 字段都报 64×64）。
它只是把启动时预载的一张皮肤反复重渲染。所以它那 4,410 rps / 226 µs/req **不含解码**，
不可与 Go 的 1,926 rps / 519 µs/req（每请求真解码）相比 —— 这是本轮最重要的纠错。
C 栈仍保留为「后备方案」，见下文条件。

### 实测数据（Go，1 核 taskset）
| 项 | 值 |
|---|---|
| 二进制 / gzip | 6,865,020 B / 2,891,693 B |
| 空闲 RSS | 5,332–6,880 kB |
| VmHWM @ c=8 | 11,548 kB |
| 吞吐 c=1 / c=4 / c=8 | 1,288–1,519 / 2,103 / 1,926–2,092 rps |
| p50 c=1 / p99 c=8 | 640–740 µs / 7.3 ms |
| CPU/请求 | 519 µs |
| 冷启动 exec→首个 200 | 18–43 ms（5 次） |
| 400 条空闲 keep-alive | +4,248 kB → **10.6 kB/连接** |

### 编码器：**池化是主杠杆，filter 是次杠杆**（亲自 A/B，min of 7×300）
| 图像 | BestSpeed 无池 | +BufferPool | fixed-Up lvl1 池化 |
|---|---|---|---|
| 精灵图(28×37) | 246 µs / 445 B | **56 µs / 445 B** | 32 µs / 410 B |
| 纯色 | 195 µs / 106 B | 20 µs / 106 B | 18.6 µs / 109 B |
| 噪声 | 241 µs / 3215 B | 127 µs / 3215 B | 32 µs / **4251 B** |
结论：**必须用 `png.Encoder{BestSpeed, BufferPool}`**（5–8×）；手写 fixed-Up 只再快 1.7×，
且在噪声/渐变上**输出变大 30%**，v1 不做。评审说的「filter=none/fixed 会被带宽反噬」成立。

### 炸弹防护：IHDR 白名单是唯一真防线，已端到端验证
- 裸 `png.Decode` 处理 552 B 的 65535×65535（含 1 行真实像素）→ **17,180 MB 分配**（已复现）。
- 我的 Go 服务先做 IHDR 白名单 → 同一文件返回 **HTTP 400，VmHWM 仅 +342 kB（→7.2 MB）**。
- `MaxBytesReader` 拦不住（它管压缩字节，不管解码面）；`GOMEMLIMIT` 也拦不住（软目标）。
- 白名单：`w==64&&(h==64||h==32) || w==128&&h==128`，depth==8，interlace==0，ct∈{0,2,3,6}。

### 其余裁决（逐条对冲突下结论）
- **渲染模型**：2D 表驱动合成器，**已定**。3D/法线/z-buffer 被全票否决，实测也支持。
- **采样公式**：`floor((d+0.5)*S/D)` **被证伪 → 弃用**。rLeg.front(12→6) 实测源行 {0,1,6,6,9,11}。
  **必须抓 fixture 逐面反解索引表**，不得用公式生成。
- **shading**：不是单一曲线。s=100 有 **5 档**（1.000 front / 0.980 / 0.922 far-leg / 0.780 side / 0.741）。
  0.922 绑定 **far/near 角色而非 lLeg UV**。side 档 0.0022 仅在 253/288 点字节精确，其余 ±1 LSB。
- **画布**：`24×33` **只在 hatLayer=outer 且头部 overlay 有 alpha>0 像素时**出现；默认 22×32。
- **view=left**：**换采另一侧面**，不是镜像成品图（红/绿不对称探针已证）。
- **outline 色**：默认 `rgb(18,17,20)`（非 18,17,17）；可由 `options.outlineColor`（`"#rrggbb"`）覆盖。
- **枚举**：pose = standing|both-up|both-legs-up|one-up|crouching|head-only；
  background = circle|solid|transparent（**`square` 非法，返回 400**）。
- **输入信封**：只收 64×64 与 128×128；**64×32 被线上拒绝** → 作为「超集扩展」需用户明确拍板。
- **背景/预览**：客户端 Canvas 做；服务端对三模式返回字节相同 → 服务端只出透明角色 PNG。
- **auto 检测**：四区 alpha 测试（(50,16,2,4),(54,20,2,12),(42,48,2,4),(46,52,2,12)），
  全透明→slim 兜底；服务端阈值与 skinview-utils 不完全一致 → README 注明为近似。

### 许可证（已核到源文件）
- Go 标准库 BSD-3-Clause；`go list -m all` 只有本模块；`GOPROXY=off` 可离线构建 → 4.3 审计为空。
- **禁拷**：tr7zw/3d-Skin-Layers（非商业）、daidr/minecraft-skin-renderer 与 supermamie/php-*（无许可证）、
  InventivetalentDev/minecraft-assets（无许可 3.2 GB Mojang 资源）。
- **不得入库**：Mojang `assets.mojang.com/SkinTemplates/*.png`（EULA 保留皮肤纹理；
  且 `1.8_Skin_Template.png` 已 404 移除，任何依赖它的结论需改引 ModelPlayer.java 或 skinview3d）。
- **可作 fixture**：`github.com/microsoft/minecraft-samples` skinpack 的 `skin_example.png`（MIT，保留声明），
  或我们程序生成的合成皮肤（首选）。
- minecraft.wiki 正文 CC BY-NC-SA 3.0 → 只可自行改写，不得粘贴。
- 仓库许可：MIT，**首次公开提交前必须存在**（7.3）。

