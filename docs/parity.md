[English](parity-EN.md) | 简体中文

# 与原站的差异（parity）

> 本文档随实现同步更新。这里只写**已经确定**的事实，不作承诺。
> v1 已实现；`go build ./...`、`go vet ./...`、`go test ./... -count=1` 全部通过。

对标的黑盒是 `https://sss.1m3.jp/api/convert`（SkinSprite Studio，闭源）。

## v1 明确不做的事

### 64×32 legacy 皮肤：不支持

v1 **不接受** 64×32（1.7 及更早）格式的皮肤。参考实现在实测中直接拒绝该尺寸，
返回 HTTP 400 与文案 `64×64または128×128のスキンに対応しています。`。
与参考实现保持一致，只接受 **64×64** 与 **128×128**。
若要支持 legacy，需要把 12 个区域逐纹素水平翻转拷贝扩展成 64×64 再走单一现代路径；
这是一个明确的超集扩展，需要单独决策，不属于 v1。

### `model=auto`：近似

slim/wide 自动判定是**近似实现**：

- 规则按 slim 专用空区的 alpha 测试（`(50,16,2,4)`、`(54,20,2,12)`、`(42,48,2,4)`、`(46,52,2,12)`），
  加「整图全透明 → slim」兜底。
- **与原站不完全一致**：实测清空全部四个空区后，参考实现仍返回 wide；其阈值行为未完全破解。
- 需要精确结果时请显式传 `model=wide` 或 `model=slim`，不要依赖 `auto`。

### 采样表：能反解的都来自 fixture，其余为近似

逐面源索引表由程序生成的 fixture 反解标定，**不是**由 `floor((d+0.5)*S/D)` 这类公式生成。
该公式已被实测证伪：`rLeg.front`（12→6）的目标行实际采到源行 `{0,1,6,6,9,11}`，公式给的是 `{1,3,5,7,9,11}`。
来源是 逐面灰度渐变探针（灰阶是去饱和的不动点），
腿与躯干正面的行映射另由 一次独立的 overdraw 探针用不同方法交叉复核。

已标定的面（见 `internal/skin/sampling.go` 的 `measuredTables`）：head front/side、
body front 行 / side、arm front/side 行、leg front/side。**未标定的面**（主要是各姿态下
才出现的、或目标列有「一列采到两个源列」无法用一维表表达的面）仍回落到
`GenerateIndexMap`，它们是**近似**，不是 parity。

### 非 standing 姿态：几何已精确，采样仍近似

四个非 standing 姿态的**可见面集合与目标矩形**已全部按逐面探针实测并写进 `poseLayout`，
由 `TestRenderPoseFaceLayout` 与 `TestRenderPoseCanvasSizes` 钉死。它们和 standing 的差别是结构性的，
不是平移：

| pose | 画布 | 与 standing 不同的地方 |
|------|------|----------------------|
| `both-up` | 28×32 | 近臂**没有正面**，露出侧面 + 底面；远臂只露一个 left 面（6 宽） |
| `both-legs-up` | 28×30 | 腿横放：一条露 top，另一条露 bottom；躯干压缩到 8 行 |
| `one-up` | 28×32 | 只有角色左臂上举并只露 left 面，其余同 standing |
| `crouching` | 28×28 | 腿折在躯干**前面**（画家序要反），近腿被压成底部两条 + 一条折痕 |

环境光遮蔽档位同样实测到位。六个姿态合起来只出现五个值（1000 / 980 / 920 / 780 / 740），
其中反直觉的一条是**抬起的手臂**：它的侧面降到 740，而它露出的底面是 980 —— 这一条是量出来的，
不是按光照推的。

**仍然近似的是采样索引表，不是几何。** 用纯色探针皮肤量档位时，五个姿态都是逐像素一致；
但换成带纹理的真实皮肤后，差异会暴露出来：

| pose | 纯色探针 | 带纹理皮肤 |
|------|---------|-----------|
| standing | 704/704 | 约 80% |
| both-up | 896/896 | 约 76% |
| both-legs-up | 840/840 | 约 66% |
| one-up | 896/896 | 约 82% |
| crouching | 784/784 | 约 75% |

原因：`sampling.go` 的 `measuredTables` 只覆盖了**行轴**和部分列轴，其余走 `GenerateIndexMap`
兜底。已实测的列映射确实不是均匀分布（例如躯干正面 8→10 是 `[0,1,2,3,3,4,5,6,7,7]`，
左臂正面是 `[0,0,1,3]`），所以兜底表会采错列。头部侧面尤其明显 —— 参考实现那里是**逐行循环移位**，
单靠一条列映射表达不了。

补齐这些表需要继续抓逐面渐变探针（参考服务限流很严，约 20 秒一次），属于后续工作。
## 已知与原站一致的行为（v1 已实现，下列各条均有测试锁定）

v1 已实现并在测试中钉死以下实测行为（测试文件见括号）：

- 只接受 64×64 / 128×128；64×32 拒绝（`internal/skin/decode_test.go` 的
  `TestDecodeSkinRejectsDecompressionBomb`，以及 `internal/httpapi/handler_test.go`）。
- 服务端**完全忽略**背景（`circle` / `solid` / `transparent` 返回逐字节相同的 PNG），
  背景与预览都在浏览器端 Canvas 绘制（`internal/skin/render_test.go` 的选项解析测试）。
- `background.mode="square"` 是无效值，返回 400；线上枚举只有 `circle` / `solid` / `transparent`
  （`TestParseOptionsRejects`）。
- `pose` 枚举：`standing` / `both-up` / `both-legs-up` / `one-up` / `crouching` / `head-only`。
  `both-arms-up`、`one-arm-up` 返回 400（`TestParseOptionsRejects`）。
- `view=left` **不是**成品图水平镜像，而是换采另一侧侧面贴图
  （`TestRenderViewSamplesTheOppositeSide`，用绿/黄不对称侧贴图复现原站探针）。
- 画布：`standing` 基础 22×32；仅当 `hatLayer=outer` **且**头部 overlay 存在 alpha>0 像素时才是 24×33
  （`TestRenderStandingCanvasHatEmpty`、`TestRenderStandingCanvasHatOpaque`、`TestRenderPoseCanvasMatrix`）。
- `skin` 分片必须显式带 `Content-Type: image/png`，否则 400。
  **这一条是有意偏离**：当前实现按字节判断而非看分片的 Content-Type（见
  `internal/httpapi/handler.go` 的 `readUpload` 注释），因为 Go 自带的
  `multipart.CreateFormFile` 会发 `application/octet-stream`；字节本身由 `DecodeSkin` 严格校验。
- 站立姿态的逐面目标矩形与采样索引表（`TestRenderStandingFaceRectsMatchCapture`、
  `TestBaseAndOverlayShareSamplingTables`）。

## 差异记录方式

每一条已知差异都应有：现象、复现输入（程序生成的合成皮肤）、期望输出、实际输出、以及是否计划修复。
没有 fixture 的差异不登记。
## 实测差异刻度（2026-11-28）

同一张合成皮肤、同一 options、model=auto pose=standing view=right hatLayer=outer
outline=0 shading=100，本地服务与原站对比，22×32 = 704 像素：

| 阶段 | 完全一致 | 差 1–2 | 差 3–8 | 差 9–32 | 差 >32 |
|---|---|---|---|---|---|
| 修复前 | 488（69.3%） | 159 | 30 | 0 | 27 |
| 修复后 | **704（100.0%）** | 0 | 0 | 0 | **0** |

修复分三步，每一步都由原站的逐像素 AO 抓取（.probe-dim2/ao.log，纯白皮肤
shading=0 vs 100）驱动，不是猜的：

1. **第一行档位**。头部下方那一行（standing 的 row 16）整行被压到 0.780 档，
   但它只属于躯干和两条手臂，腿的第一行不变暗。旧实现把它当成「每个正面的
   第一行」，所以腿也被错误压暗。
2. **远臂侧面细条**。原站在 x=18 有一列 0.780 的侧面细条，与躯干在 x=8 的细条
   同构，旧实现完全没有画这一列。
3. **增益取整**。原站是四舍五入而非截断：255×0.920 得 235（截断是 234），
   255×0.780 得 199（截断是 198）。这一条修掉了全部 189 个 1–8 LSB 的像素。

关于「是不是采样了盒子的上表面」：不是。逐面探针证明把 up 面单独上色时，12 个
部位的输出包围盒全部为空；shading=0 的灰度渐变探针也证明 row 16 读的是正面
矩形的第 0 行。变暗是同一行换了档位，不是换了采样源。

复现方法：本地起服务，同一张皮肤同一份 options 同时请求本地 /api/convert 与原站，
解码两个 base64 PNG 后逐像素取最大通道差。原站要求 options 八个字段全部存在，
缺 background 直接返回 400。
