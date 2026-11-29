[English](CONTRIBUTING-EN.md) | 简体中文

# 贡献指南

## 构建与测试

```sh
go build ./...            # 退出码 0
go vet ./...              # 退出码 0
go test ./... -count=1    # 退出码 0；各包均为 ok（web 包为 [no test files]）
```

验收环境：Go 1.27.x（开发机实测 1.27.4，Windows/amd64；部署目标 linux/amd64）。

以上三条命令在干净的工作树上全部成功。唯一没有测试的包是 `web`（只放内嵌静态资源），
`go test` 对它的输出是 `[no test files]`，不是失败。启动服务用
`go run ./cmd/skinsprite`，默认监听 127.0.0.1:8080。

## 硬性约束

1. **只用 Go 标准库。** 不引入任何第三方模块。提交前自检：
   ```sh
   go list -m all     # 必须只有 github.com/DreamSkySoapyWater/skinsprite 一行
   ```
2. **不拷贝现有皮肤渲染器的代码。** 实现依据是公开的皮肤格式与实测行为，不是别人的源码。
   已知不可用的上游：`tr7zw/3d-Skin-Layers`（非商业限制）、`supermamie/php-Minecraft-3D-skin`
   与 `daidr/minecraft-skin-renderer`（无许可证）。
3. **不入库 Mojang 素材。** 测试 fixture 必须由本项目代码程序生成，不得提交
   `assets.mojang.com` 的皮肤模板或任何真实用户皮肤。
4. **不提交生成物。** `dist/`、`_captures/`、`*.exe`、`*.test` 已在 `.gitignore` 中。
5. **文档双语。** 改 `README.md` 就同步改 `README-EN.md`（反之亦然），首行语言互链必须保留。

## 提交信息

格式 `type(scope): 描述`，`type` 只用 `feat` / `fix` / `docs` / `refactor` / `test` / `chore` / `perf`。
写**为什么改**，不只写改了什么。

例：`feat(skin): add IHDR allowlist before decode`

## 提 PR 的步骤

1. 从 `main` 拉分支，不要直接往主分支堆提交：`git switch -c fix/短描述`。
2. 改完先跑一遍本页「构建与测试」里的四条命令，全绿再继续。
3. 只暂存本次意图修改的文件；**不要用 `git add -A`**（会把本地脏文件带进提交）。
4. 提交，message 按上一节的格式。
5. 推分支并开 PR：`git push -u origin fix/短描述`，然后在 GitHub 上点 Compare & pull request。
6. PR 描述里写清：改了什么、为什么改、怎么验证的。改了渲染行为要附
   「像素级对齐」一节要求的前后差异。
7. CI 目前不存在，所以**没有自动检查替你兜底** —— 第 2 步是你唯一的门禁，请实际跑过再开 PR。

## 像素级对齐

渲染输出是逐像素比对的对象。任何影响采样、去饱和、AO 乘子或描边的改动，
都必须在 PR 里附上 golden fixture 的前后差异说明；没有 fixture 覆盖的行为不要「顺手优化」。

## 报告问题

安全相关问题请走 [SECURITY.md](SECURITY.md) 的私有渠道，不要开公开 issue。
