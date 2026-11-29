[English](README-EN.md) | 简体中文

# tools/ —— 探针与验收工具

本目录里是两个**只为开发与验收存在**的 Go 程序，以及一个把它们串起来的 bash
脚本。它们都不进服务二进制，也不被 `cmd/skinsprite` 引用。

| 文件 | 作用 | 会不会对外发请求 |
|------|------|------------------|
| `probe/main.go` | 抓取原站 sss.1m3.jp 的参照输出（黑盒 oracle 探测） | **会**（仅合成皮肤，限速） |
| `loadgen/main.go` | 压测 / 冷启动 / 炸弹 / 空闲连接测量客户端 | 只对**本机**服务 |
| `acceptance.sh` | 测量并断言 `docs/design-notes.md` 的验收数字 | 只对**本机**服务 |

只依赖 Go 标准库。`go list -m all` 仍然只有本模块一行。

---

## 一、`acceptance.sh` —— 验收脚本

### 它做什么

按顺序测量并断言 docs/parity.md 记录的每一项验收数字：

1. 用 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w"`
   交叉编译，断言**原始体积 ≤ 7.2 MiB**、**gzip -9 ≤ 3.0 MiB**；
2. 有 `readelf` 时顺带确认是**真静态**（无 dynamic section / 无 `PT_INTERP`）；
3. 在本地盘上启动服务 N 次，测量 **exec → 首个 `/healthz` 200** 的冷启动时间；
4. 读 `/proc/<pid>/status` 的 **VmRSS**（空闲足迹），同时打印 **VmSize**；
5. 发**解压炸弹**（68 字节、IHDR 声称 65535×65535），断言 **HTTP 400** 且
   **VmHWM 增幅 < 512 kB**；
6. 跑并发负载：**c=1** 的 rps / p50 / p99，**c=4** 的 rps，**c=8** 的 VmHWM；
7. 挂 **400 条空闲 keep-alive 连接**，断言 RSS 增量 ≤ **4.8 MiB**；
8. 有权限时在 **cgroup v2 `memory.max=32MiB`** 里跑 c=16，断言**零失败、零 OOM**；
9. 打印 **PASS / FAIL / SKIP** 表格，有任何 FAIL 就退出码 1。

### 怎么跑

```sh
# 在仓库根目录
bash tools/acceptance.sh

# 想看得更细：每个 phase 的原始 loadgen 输出
bash tools/acceptance.sh --verbose

# 快速冒烟（不改变判定口径，只缩短每段负载）
bash tools/acceptance.sh --duration 1s --warmup 200ms --latency-runs 1 --runs 3

# 没有 root 或不想动 cgroup：跳过那一行（会记为 SKIP）
bash tools/acceptance.sh --skip-cgroup
```

退出码：`0` 全过（可能有 SKIP）、`1` 有 FAIL、`2` 环境不成立（没工具链 / 不是 Linux /
测不到数）。`--help` 列出全部预算开关。

### Windows 上会怎样（重要）

在 Git Bash 里直接跑，脚本会**自动把自己转发进 WSL**，因为验收数字是 **Linux
`/proc` 的数字**。

原因写在 `docs/design-notes.md` 和 [docs/runtime-choice.md](runtime-choice.md)：同一个 Go 服务，
Windows `tasklist` 报 14 MB 的 WorkingSet，Linux `/proc/<pid>/status` 报
**2.9–6.5 MB** 空闲 RSS —— 前者把 Linux RSS 说大约 **4 倍**。把 Windows 的数字
当验收结果汇报，等于把一个错 4 倍的数写进验收表。所以本脚本**宁可不测，也不输出
Windows 进程内存**：没有 WSL 时它直接退出码 2 并说明原因，让你去 Linux 机器上跑。

同理，**绝不要用 VmSize 选机器**：Go 进程会保留约 **1.26 GB** 地址空间
（arena 映射），而 VmRSS 只有 6–12 MB，两者差两个数量级。脚本把 VmSize 打出来
就是为了提醒这件事，没有任何一行断言它。

### 本机实测（供对照）

20 核共享的 WSL2 Debian（kernel 6.18）、服务 `taskset -c 0` 单核固定：

```
PASS   binary size (raw)          7344288 B       <= 7549747 B
PASS   binary size (gzip -9)      3095416 B       <= 3145728 B
PASS   cold start (median)        11-15 ms        <= 60 ms
PASS   idle RSS                   6748 kB         <= 7680 kB
PASS   bomb: status               400, ok:false   == 400
PASS   bomb: VmHWM delta          12-16 kB        <= 512 kB
PASS   load c=1 rps (best of 3)   1384 rps        >= 1200 rps
PASS   p50 @ c=1 (median)         665 us          <= 900 us
PASS   p99 @ c=1 (median)         1217 us         <= 1500 us
PASS   load c=4 rps (best of 3)   2401 rps        >= 1900 rps
PASS   VmHWM @ c=8                12244 kB        <= 13312 kB
PASS   400 idle conns             4612 kB         <= 4915 kB
PASS   cgroup 32MiB @ c=16        0 failures, 0 OOM
```

### 两条容易看错的口径

- **吞吐断「N 次里最好的那次」，延迟断「中位数」。**
  `docs/design-notes.md` 自己的编码器表就写着 "min of 7×300"：这台机器（以及任何共享型
  VPS）都有邻居，一个 3 秒窗口运气不好能腰斩吞吐而代码一行没改。延迟则相反 ——
  最好的 p99 说明不了尾部，所以取中位数。脚本会把每次结果都打出来，不藏样本。
- **负载用的皮肤是按文档校准的，不是随手生成一张。**
  `loadgen` 生成 64×64、40 色、652 字节的合成皮肤，实测**每请求约 520 µs 服务端
  CPU**，对应 `docs/design-notes.md` 记录的 519 µs。这不是装饰：同一台服务在 218 字节纯色皮
  上是 403 µs/请求，在 2.6 KB 密梯度上是 728 µs/请求 —— 换张皮肤就能让 c=4 那行
  通过或失败。脚本会打印实测 `cpu/req`，一旦它偏离 519 µs，rps 那两行比的就是
  另一种工作量了。

### 预算从哪来 / 能不能改

默认值全部来自 `docs/design-notes.md`「验收数字」，且是**单 vCPU、服务固定在一个核上**测的。
脚本复现同一协议：服务 `taskset -c 0`，压测端固定到其余核。

需要改预算的场景只有一种：目标机器明确达不到记录值（比如更弱的 VPS、或者换到
9p/NFS 上跑）。那也应该**改 `docs/design-notes.md` 并写明理由**，而不是在 CI 里悄悄放宽 ——
用放宽的预算跑出绿色，不是验收。所有预算都有同名开关，`--help` 里有默认值。

`--no-pin` 可以关掉固定核，但那两行吞吐就**不可比**了：Go 进程摊到多个核上会付
调度与跨核 cache 迁移的成本，而这些成本与每请求 ~200 µs 的工作量同阶
（`docs/design-notes.md`「并发」一节），实测反而更慢。

---

## 二、`probe/` —— 参照抓取（oracle 探测）

### 它做什么

把**程序生成的**皮肤发到原站 `https://sss.1m3.jp/api/convert`，抓回参照输出，
用来**反解采样索引表和画布尺寸**，而不是靠猜。原始站是闭源服务，只能当黑盒 oracle。

### 三条硬规矩

1. **必须限速。** 默认 `-interval 12s`（每 12 秒一个请求）、`-cap 120`（单次
   调用最多 120 个请求）。这不是建议，是前提：这是一台别人的生产服务器，不是
   我们的压测靶子。**不要**为了一次抓完而调小 `-interval` 或调大 `-cap`；
   单次跑不完就分几次跑，抓取是**可续跑**的（manifest 里已有的 id 会跳过）。
2. **只能发合成皮肤。** 探针只在本文件里用 `image/png` 现画（纯色填充、灰度梯、
   逐纹素唯一编码、左右不对称色块），**从不读磁盘上的 PNG**，**从不发真实用户
   皮肤**。这既是 `PROJECT-RULES` 3.2/4.1 的要求，也是不要碰任何别人的数据的底线。
3. **只读。** 只调 `POST /api/convert` 这一个公开端点，不带 cookie、不带鉴权、
   不做并发、不扫路径。

### 怎么跑

```sh
# 先看计划，一个请求都不发（强烈建议每次都先 dry-run）
go run ./tools/probe all -dry-run

# 按子命令抓，进度落在 ./_captures/
go run ./tools/probe matrix      # pose × hatLayer × outline 的画布扫描 + 空帽子对照
go run ./tools/probe faces       # 逐面灰度探针，反解采样索引表
go run ./tools/probe view        # 左右不对称探针，证明 view=left 是换采样不是镜像
go run ./tools/probe bomb        # 64×32 / 错尺寸 / IHDR 超尺寸被拒

# 只跑某个 id，或每个 id 抓两遍做稳定性对照
go run ./tools/probe faces -only rLeg       # 只抓 id 含 rLeg 的
go run ./tools/probe all -repeat 2          # 每个 id 抓 2 遍（-r2 后缀）

# 断点续跑：同一条命令再跑一遍，已完成的 id 自动跳过
go run ./tools/probe all
```

常用开关：`-base`（换端点）、`-out`（换输出目录）、`-timeout`、`-retries`、
`-variant grey|ramp`（faces 的编码）、`-no-dos`（跳过 bomb 里两个 IHDR 超尺寸
探针，如果不想给对面制造大分配压力）。

产物是 `_captures/<id>.png`（输入）、`_captures/<id>.json`（选项 + 响应元数据 +
`probe_map`）、`_captures/<id>-out.png`（对方接受了才有），加上
`_captures/manifest.json`（含输入 sha256、期望尺寸、解出来的像素 sha256，用来续跑
和比对）。`_captures/` 已被 `.gitignore` 覆盖，**永不入库**。

`faces` 子命令抓回来的 `probe_map.row_map` / `col_map` 就是**从 fixture 反解出的
索引表**，是拿来直接写进渲染器的，不是公式推的 —— `floor((d+0.5)*S/D)` 已被实测
证伪（`docs/design-notes.md`：rLeg.front 12→6 的源行是 {0,1,6,6,9,11}）。

---

## 三、`loadgen/` —— 测量客户端

`acceptance.sh` 用它，也可以单独跑。**只对本机服务发请求**，皮肤和炸弹都是它自己
生成的。

`load` 的结果行是机器可读的，脚本按空格切 `key=value`：

```
RESULT mode=load c=1 requests=4293 errors=0 bad=0 rps=1464.9 p50_us=650 p90_us=810 p99_us=1080 max_us=2860 bytes=2900000 cpu_us_per_req=493
RESULT mode=coldstart runs=5 ok=5 min_ms=11.20 median_ms=12.30 max_ms=14.00
RESULT mode=health status=200 waited_us=1330
RESULT mode=bomb status=400 ok_body=false bytes=68 elapsed_us=1520
RESULT mode=idleconns n=400 connected=400 failed=0 delta_kb=4612 held_ms=200
```

`cpu_us_per_req` 只有带 `-pid` 时才有：它是服务端自己的 CPU 时间
（`/proc/<pid>/stat` 的 utime+stime）除以请求数，用来说明**这次测的是多重的活**，
与主机快慢无关。

几个模式的区别：`errors` 是传输失败（连不上、读不出），`bad` 是**收到了但不是
合法成功响应**（非 200，或 200 但身体里没有 `"ok":true`）。压测时这两个都必须为
0，否则测的是错误路径。

单独用法示例：

```sh
go run ./tools/loadgen -mode load -url http://127.0.0.1:8080 -c 8 -d 5s -pid <pid>
go run ./tools/loadgen -mode coldstart -bin ./skinsprite-linux-amd64 -runs 10
```

---

## 四、改这些工具时的注意事项

- **不要给 `loadgen` 加第三方依赖。** 它的价值之一就是和被测服务共用同一套工具链
  与标准库。
- **`bodies` 共用同一个 multipart boundary。** `buildBodies` 只返回一个
  `Content-Type`，所以每张 body 都用固定的 `boundary` 常量。改成
  `multipart.Writer` 的随机 boundary，除了第一张，其余每张都会被服务端当成坏
  multipart —— 这个 bug 真的出现过，压测结果里表现为成千上万个 `bad`。
- **skin 分片必须带 `Content-Type: image/png`。** Go 的 `CreateFormFile` 发的是
  `application/octet-stream`，原站直接 400（`docs/design-notes.md` 坑 #1）。要用
  `CreatePart` 手工设头。
- **`VmHWM` 才是炸弹那行的正确读数**，不是 `VmRSS`：能分配又立刻释放的大块内存，
  采样时 VmRSS 可能已经回落了。
- **冷启动计时从 `exec` 之前开始**（`cmd.Start()` 之前取 `t0`），否则 fork+exec
  被藏掉了，数字会好看得没有意义。
