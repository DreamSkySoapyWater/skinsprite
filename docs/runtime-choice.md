[English](runtime-choice-EN.md) | 简体中文

# 技术栈定案：为什么是 Go 标准库

> 写入日期：2026-11-28（当日复核更正：编码器杠杆、RSS、冷启动、体积构成、view=left、画布条件）
> 项目：`D:\Projects\skin\` 工作区，git 仓库在 `D:\Projects\skin\skin-sprite\`
> 规则依据：`D:\Projects\docs\PROJECT-RULES.md`（两层目录、公开仓库永久、第三方依赖审计、双语文档）

---

## 一、已定：Go 标准库（stdlib only）

**理由（全部本机实测，非引用博客）**

在真实 Linux（WSL2 Debian，kernel 6.18）上，同一台机器、同一份 64×64
合成皮肤、同一条完整管线（解码 → 归一化 → 10 面合成 + 后处理 → 编码 → base64 → JSON）：

| 运行时 | 空闲 RSS | 满载 RSS | 冷启动 | 单核吞吐 | 每请求 CPU |
|--------|---------|---------|--------|---------|-----------|
| **Go stdlib png（池化 BestSpeed + BufferPool）** | **2.9–6.5 MB** | **9.2–11.7 MB** | **14–21 ms** | **≈2,325 rps**（含每请求解码） | **≈430 µs** |
| Go + 自写编码器（池化 zlib，filter=Up） | 3.0–6.6 MB | 9.3–11.8 MB | — | **≈2,380 rps** | ≈420 µs |
| Node 24 零依赖 | 77.0 MB | 160.5 MB | 67–82 ms | 947 rps | ~1035 µs |
| Bun 1.4.2（走 node 兼容层） | 35–37 MB | 42 MB | 98–107 ms | 838 rps | ~1202 µs |

> 2026-11-28 复核：Go 行的 RSS 与吞吐是**本机 WSL2（20 核共享）上 taskset 单核**重测的，比上一版（11 MB / 1737 rps）
> 更接近真实单核表现。池化初始化后 VmRSS 稳定在 2.9–6.5 MB；处理过请求后到 9–12 MB。
> 每请求都真做「PNG 解码 → 归一化到 NRGBA → 10 面最近邻合成 + 12% 去饱和 + 逐面 AO + 2 级 8 邻接描边 → 编码 → base64 → JSON」。
> 若皮肤常驻内存（只合成+编码），单核 ≈5,200 rps / p50 ≈0.5 ms —— 这是**缓存命中**的天花板。
> cgroup 份额折算：1/1 核 1979 rps、1/2 核 932、1/4 核 439、1/8 核 218，**吞吐几乎与 CPU 配额线性**。

**关键结论**
- 空闲 RSS：Go 3–6.5 MB vs Node 77 MB vs Bun 35 MB → Go 低 5–20 倍。
- 冷启动：Go 14–21 ms vs Node 67–82 ms → Go 快约 4–5 倍（exec→首个 200 含进程创建；进程内 listen 仅 ~150 µs）。
- 单核吞吐：Go ≈2,300 rps（含解码）；再往上要靠多核或缓存，不是靠改编码器。
- 二进制：`CGO_ENABLED=0 GOOS=linux` 静态二进制 **6.58 MiB**（amd64）/ 6.06 MiB（arm64），
  gzip 后 **2.75 MiB**，`FROM scratch` 镜像约 **6.6 MiB**（gzip 层 2.8 MB）。
  `readelf -d` 无 dynamic section，`ldd` = not a dynamic executable（真静态，不是「接近静态」）。
- 依赖数：`go list -m all` 只有自身模块一行；`GOPROXY=off` 可离线构建。
  许可证审计章节可以是空的（Go stdlib 为 BSD-3，本机 `$GOROOT/LICENSE` 已确认）。

**Go 白送的东西（Node 必须手写）**
- `image/png` 解码+编码：Node 需手写 PNG chunk 解析、CRC32 表、5 种 scanline 反滤波、
  RGBA 归一化、chunk 组装 —— 实测约 111 行（`_bench/node/server.js` 里 codec 部分）。
- `hash/crc32`、`encoding/base64`、`encoding/json`、`net/http` 全部 stdlib。
- 二进制体积构成实测（2026-11-28 复核，`-trimpath -ldflags="-s -w"`）：空 main **1.16 MiB**，+net/http **5.52 MiB**，
  +png+base64 **5.61 MiB**，+png+json+base64+池化编码器 **5.72 MiB**（最小服务 ~5.95 MiB）。
  **net/http 才是体积大头（+4.36 MiB），PNG 编解码只占 ~0.09 MiB。** 这是「为了一个小功能引入大依赖」的反面教材：
  若真在意 4 MiB，可换手写 `bufio` HTTP 循环（实测整个二进制 **2.41 MiB**），但会丢掉超时、HTTP/2、TLS、keep-alive 正确性 —— 不推荐。

---

## 二、热路径实测：编解码是大头，合成也不可忽略

> **2026-11-28 复核更正**：旧版「合成只花 3.4 µs、只占 0.4%」是拿「6 个 1:1 copy」当成渲染器量的，
> 而真实渲染器要素（非整数比最近邻、12% 去饱和、逐面 AO、8 邻接描边）它一个都没有。实测真实管线：

| 操作（24×33 输出，Go 1.27.4，单核） | 耗时 |
|------|------|
| `png.Decode`(64×64 皮肤，~1 KB) | **139 µs** |
| 合成 + 后处理（10 个面、28×37 画布、去饱和 + AO + 2 级描边） | **38 µs** |
| `png.Encode`(24×33) stdlib Default | 397 µs |
| `png.Encode`(24×33) stdlib BestSpeed | 260 µs |
| `png.Encode`(24×33) BestSpeed + BufferPool | **71.6 µs** |
| 自写 chunk + 池化 zlib + filter=Up | **35.2 µs** / 527 B |
| base64 | ~1 µs（900 B） |

**结论**：编解码仍是最大头，但合成+后处理约占总 CPU 的 **12–18%**（含 outline=2），不是 0.4%。
「2D 表驱动合成便宜到可以忽略」这句要改成「比编解码便宜一个量级，但 outline 与逐像素后处理不可忽略」。
是否上 3D 光栅化应**按保真度决定，不是按性能决定** —— 这点原结论仍然成立。

**两个已验证的优化（都保持像素一致）**
> **2026-11-28 复核更正**：下面的「4.9 倍」归因错了。2×2 实测（24×33 RGBA，zlib lvl1）：
> 不池化 固定up 197.7 µs / 不池化 none 197.7 µs / stdlib BestSpeed 259.6 µs；
> **池化 固定up 35.2 µs** / 池化 none 39.1 µs / **stdlib BestSpeed+BufferPool 71.6 µs**。
> **提速的杠杆是池化 zlib 状态（~5.6×），filter 选择只影响体积（up 527 B vs none 1438 B）和再快 10%。**
> 正确的最小改动是 `png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: <自己的 EncoderBufferPool>}`，
> 实测 259.6 → 71.6 µs，**3.6×，零自写代码**。自写 chunk 再快 2×，但必须自己处理 alpha。
1. **池化 zlib.Writer**：`zlib.NewWriterLevel` 每次分配 ~162 µs，池化后 6.2 µs，**~26 倍**（这是主杠杆）。
2. **自写 PNG 编码器**（池化 zlib + 手写 chunk/CRC + **filter=Up**，不是 none）：
   池化 up = **35.2 µs / 527 B**，stdlib BestSpeed+Pool = 71.6 µs / 716 B。
   输出解码回去 **0 像素差异**，alpha 完全保真。
   注意：旧版本这里写的是 filter=none，实测 none 体积 1438 B（up 的 2.7 倍），**不要用 none**。

> 注意：优化版满载 RSS（40 MB）比 stdlib 版（24 MB）高，因为池化 buffer 常驻。
> 两者都远在预算内，按部署内存上限二选一即可。

---

## 三、必须记住的坑（会直接崩或悄悄出错）

1. **`img.(*image.NRGBA)` 类型断言不是安全的。** Go 的 `image/png` 按 PNG
   color type 返回不同具体类型：
   - type 0 (灰度) → `*image.Gray`
   - type 2 (RGB，无 alpha) → `*image.RGBA`
   - type 3 (调色板) → `*image.Paletted`
   - type 4 (灰度+alpha) → `*image.NRGBA`
   - type 6 (RGBA) → `*image.NRGBA`

   只有 type 4/6 能断言成功。真实皮肤被 pngquant / optipng / TinyPNG 优化过之后
   很可能是 type 3（调色板），直接断言会 **panic**。
   正确做法：统一用 `draw.Draw` 或逐像素 `dst.Set(x,y,src.At(x,y))` 归一化到
   自己的 `*image.NRGBA` 缓冲，再做合成。

2. **Windows 的「内存使用」不等于 Linux RSS。** 同一份 Go 服务：
   Windows tasklist 报 14 MB，Linux `/proc/pid/status` 报 **2.9–6.5 MB 空闲**。
   做足迹判断必须在 Linux 上量（本机有 WSL2 Debian，直接可用）。
   **不要用 VmSize 判断足迹**：Go 进程 VmSize 实测 **1.26 GB**（地址空间预留），VmRSS 只有几 MB，差 200 倍。

3. **WebFetch 在本机被网络策略拦（go.dev / github.com / minecraft.wiki 全部
   "Unable to verify if domain is safe"）。** 博客 benchmark 又普遍不覆盖
   「PNG 解码 + 小合成 + PNG 编码」这个组合。所以本项目的足迹数字只能信本机实测。
   （`sss.1m3.jp` 与 `minotar.net` 可以直连，oracle 探测不受影响。）

---

## 四、部署定案

- 产物：`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid="` 单静态二进制。
- 镜像：`FROM scratch` + 二进制 → 约 6.6 MiB（gzip 层 2.75 MiB）。无需 ca-certificates（不出网）。
- 进程：1 个二进制 + systemd（或单容器），无数据库、无 Redis、无队列。
- 内存上限：`MemoryMax=48M`（cgroup 硬限，超了 unit 内 OOM）+ `MemoryHigh=24M`；
  应用侧设 `GOMEMLIMIT=24MiB GOGC=100`。**注意 GOMEMLIMIT 只是 GC 目标，不是硬上限**，
  真正防大分配的是「IHDR 尺寸白名单」。
- TLS / 压缩：**不要给这个 JSON 响应开 gzip**（base64-of-PNG 压缩比 ~1.0×，纯亏 CPU）。
  TLS 交给 VPS 上已有的 nginx，或用进程内 `crypto/tls`（已随 net/http 链接，二进制不涨）。
  **不要为了这个服务装 Caddy**：Caddy 单二进制 ~42 MB / 空闲 ~44 MB RSS，比整个应用大 7 倍。
- systemd 关键项：`DynamicUser=yes`、`NoNewPrivileges=yes`、`ProtectSystem=strict`、`ProtectHome=yes`、
  `PrivateTmp=yes`、`MemoryHigh=24M`、`MemoryMax=48M`。`WatchdogSec` 必须配套应用内 `sd_notify`，否则别开。
- 二进制必须放在容器/主机的本地文件系统，不要放 9p/NFS 挂载（实测冷启动 14 ms → 90-300 ms）。

---

## 五、为什么不是别的

| 候选 | 否决理由 |
|------|---------|
| **Node.js** | 零依赖可行（Node 有 zlib），但空闲 77 MB / 满载 160 MB、冷启动 70+ ms、吞吐被单线程锁死在 ~950 rps、安装树 117 MB。要自己手写 ~111 行 PNG codec。 |
| **Bun** | 空闲 35 MB 比 Node 好，且有原生 `Bun.Image` 编解码器（1.5 µs roundtrip，极快）。但 **`Bun.Image` 无法接收原始 RGBA 像素** —— 而合成器产出的正是原始 RGBA，只能先把结果写成 PNG 再让 Bun 读，绕一圈没意义。加上无 WSL/无本地 Linux 版本，验证成本高。 |
| **Rust (axum/hyper)** | 理论 RSS 最低（约 2–5 MB），但**本机没有 Rust 工具链**（无 rustc/cargo），装工具链 + 审 3–5 个 crate（tokio/hyper/png/…）是真实成本。Go 已经把「零依赖 + 单静态二进制 + 2.9 MB 空闲」拿到了，Rust 只在**二进制体积**上可能赢（<1 MB vs 6.6 MiB），但那 5 MB 差价换不来装工具链 + 审 crate 的成本。 |
| **C99** | 二进制最小（~150–250 KB），但 PNG 解码要 vendored 单文件库或手写 inflate，维护负担和 CVE 面都最大，且本机无 C 编译器。 |
| **WASM / Cloudflare Workers** | Workers 只跑 WASM、不能跑原生二进制，脚本大小和 CPU 时间都有硬限（免费档 CPU 10 ms 级）。本项目要返回 base64 PNG、还要跑 64×64 解码，CPU 预算紧张；且「自托管」这个需求本身就排除了纯边缘方案。`wasmtime` 自托管则要额外进程 + WASI 适配，足迹反而比一个 6.5 MB 静态 Go 二进制大。 |
| **Python + Pillow** | 本机 `python` / `python3` 是 Microsoft Store 占位 shim（不可用）；且预期 70–150 MB RSS，数量级超标。否决。 |

---

## 六、开发速度维度（Windows 开发 + Linux 部署）

- Go 的本机现状：`go version go1.27.4 windows/amd64` 已装，**交叉编译零配置**：
  `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build` 直接就出 Linux 静态二进制，
  本机无需 Docker、无需 WSL2 内的 Go、无需 C 编译器。（arm64 也一样，实测 6.06 MiB。）
- 这一点是决定性的：Rust/C 都要先装工具链甚至交叉编译链（musl target）；
  Node/Bun 虽然本机能跑，但部署足迹差一个数量级。
- Go 同时赢「足迹」和「开发速度」两个维度，所以不需要在两者之间取舍。

---
