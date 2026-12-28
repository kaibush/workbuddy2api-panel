# 上游同步与 fork 扩展

本 fork 是 `kaibush/workbuddy2api-panel`，直接上游是
[`misakano7545/workbuddy2api-panel`](https://github.com/misakano7545/workbuddy2api-panel)。
README 中的 Sliverkiss / linguo2625469 说明来自直接上游，描述它自己的来源。

## 保留提交历史

使用普通 merge 同步 `upstream/main`，保留上游原始提交 SHA、作者、时间与父提交，
也保留已有 fork 提交和 merge 关系。不用 rebase、squash、cherry-pick 或强推替代同步。
后续合并会以之前已合入的上游提交为共同祖先，只处理新增改动。

部署目录中的 `upstream/` 是纯上游检出，`source/` 才是 fork 工作区。
先确认两处工作区干净；若有未提交改动，先单独处理，避免混入同步提交。

在 `upstream/` 更新纯上游检出：

```bash
git fetch origin --prune --tags
git merge --ff-only origin/main
```

在 `source/` 同步并检查合并：

```bash
git fetch origin --prune
git merge --ff-only origin/main
git fetch upstream --prune --tags
git log --oneline HEAD..upstream/main
git merge --no-ff --no-commit upstream/main
git diff --cached --check
```

若提示已经是最新版本，跳过 merge 提交。需要解决冲突时，优先保留上游主体逻辑，
在独立 fork 文件中适配扩展；检查相邻代码的语义变化，即使 Git 没有报告冲突。

验证合并后的工作区（需要 Go 与 Node.js；缺少 Node.js 会跳过部分前端行为测试）：

```bash
go test ./...
WB2A_PARITY=1 go test ./internal/upstream -run TestOfficialParity -v
CGO_ENABLED=0 go build ./...
node --check internal/panel/app.js
node --check internal/panel/fork_ext.js
```

验证通过后，在 `source/` 提交并正常推送，不推送从上游取得的版本标签：

```bash
git commit -m "Merge upstream/main into main and keep fork extensions decoupled"
git merge-base --is-ancestor upstream/main HEAD
git rev-list --count HEAD..upstream/main  # 应为 0
git push origin main
```

merge 提交只承载上游同步及必要兼容修复；新增 fork 功能和文档用独立提交。
源码合并不等于线上升级。推送 main 会触发 fork 的 binaries 与 docker-ghcr 工作流，
需要部署时再使用构建成功的固定 SHA 镜像，并在部署目录的 `README.deploy.md` 中记录。
不要为上游同步改写版本号或重新创建上游标签；fork 发版规则见 `AGENTS.md`。

## 扩展边界

| 扩展 | 独立文件 / 接入方式 |
| --- | --- |
| 配置默认值、环境变量、托管字段 | `cmd/server/fork_config.go`；`config.go` 保留少量函数调用 |
| 11140 熔断参数与热更新 | `cmd/server/config_restriction.go`、`internal/server/restrict_policy.go` |
| 会话负载均衡 | `cmd/server/session_balance.go`、`internal/session/balance.go`、`internal/pool/load.go` |
| 托管探测保护 | `cmd/server/hosted_probe.go`、`internal/server/hosted_probe.go` |
| 前端扩展、脚本指纹与路由 | `internal/panel/fork_ext.js`、`fork_ext.go`；通过 `registerForkRoutes()` 接入 |
| 账号详情、代理均衡、批量删除 | `internal/panel/account_detail.go`、`proxies_balance.go`、`proxies_batch_delete.go` 与 `internal/proxypool/` 独立实现 |

尽量在这些文件中维护 fork 行为，避免扩大对上游 `app.js`、`index.html`、
`config.go`、`main.go` 的修改面。已有接入点在同步时保留；上游提供等效能力后，
经过行为验证再减少重复实现。

每次同步检查 `git diff upstream/main HEAD`：变化应仍集中在 fork 扩展及必要接入点，
不会重新改写上游整文件。前端测试还要覆盖脚本加载顺序、代理批量删除、
账号代理状态同步、负载均衡与托管探测配置；后端保留熔断、会话路由与配置热更新测试。
