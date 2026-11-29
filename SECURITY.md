[English](SECURITY-EN.md) | 简体中文

# 安全策略

## 支持的版本

**本仓库尚未发布任何带版本号的 release。** 目前只维护 `main` 分支的最新提交。

| 版本 | 支持 |
|------|------|
| `main` 分支最新提交 | yes |
| 任何更早的提交 | no |

在有第一个 tag 之前，报告问题时请附上你构建所用的 commit SHA。

## 报告漏洞

**请勿开公开 issue、讨论区帖子或 PR。**

请使用 GitHub 的私有安全公告渠道：

<https://github.com/DreamSkySoapyWater/skinsprite/security/advisories/new>

（仓库页 → Security → Advisories → Report a vulnerability。）

报告中请尽量包含：复现步骤、受影响的 commit/版本、输入文件（如果是合成的探针图请附生成代码；
**不要**附带真实用户的皮肤）、以及你判断的影响面。

## 响应时间

- 3 个工作日内确认收到。
- 10 个工作日内给出初步评估（是否成立、严重级别、大致修复计划）。
- 修复与公告的时间线视严重级别与复现难度协商；修好后再公开细节。

## 范围

重点关注：

- **解码前的资源耗尽**：`png.Decode` 会按 IHDR 声明的尺寸先分配内存，必须在解码前用
  `png.DecodeConfig` 或自解析 IHDR 做尺寸/位深/交错的白名单校验。能绕过该白名单的输入即为有效漏洞。
  解码器还会限制 PNG chunk 数量与 IDAT 累计大小，避免合法体积的请求用几万个空 chunk 放大 CPU。
- 上传体积限制绕过、multipart 解析中的越界读写。
- **请求头放大 DoS**：`If-None-Match` 是原地扫描的；能把大请求头变成大分配的改动即为有效报告。
- 路径穿越 / 任意文件读取（服务端不应读写用户提供的路径）。
- 响应头注入、JSON 响应构造中的注入。

不在范围内：与原站 sss.1m3.jp 的输出差异（这是 bug，请开普通 issue 或走 parity 文档）；
依赖漏洞（本项目零第三方依赖）。
