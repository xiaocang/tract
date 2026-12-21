# Tract Mode：Coding Agent Harness 通用集成规范

**版本：v0.1**

Tract Mode 是一种与具体 Coding Agent 框架无关的双态门禁工作流。它把契约编辑和实现编码隔离开来，让正常实现路径保持低摩擦，同时让契约篡改、返工解锁和验证失败具有明确、可追踪的结果。

本规范约束 Harness 的行为，不改变 Tract CLI 的职责。Harness 负责模式状态、文件写权限、封口哈希、人工批准、测试编排和证据目录。Tract CLI 负责确定性的静态校验、证据裁决和结构化诊断。

## 1. 职责边界

| 能力 | 负责方 | 约束 |
| --- | --- | --- |
| 模式状态机、写拦截、Manifest Seal | Harness | Seal 与会话台账保存在仓库外的 append-only 状态文件 |
| 项目测试与证据录制 | Harness | 每次验证使用独立临时证据目录 |
| 静态校验、`check` 裁决、诊断 | Tract CLI | 不内置测试编排，不感知 Agent 会话态 |
| 最终合并验证 | 独立 CI | 本地 Harness 不能替代干净工作树上的 CI |

Harness 不应向 Tract CLI 引入 `tract run`，也不应把 Agent 会话状态写入 Tract 协议或仓库。

## 2. 状态模型

Harness 维护以下最小状态，并应记录封口与返工次数：

```json
{
  "mode": "TRACT_ON | TRACT_OFF",
  "seal": {
    "manifest_sha256": "...",
    "file_hashes": {"contracts/x.tract.yaml": "..."},
    "sealed_at": "..."
  },
  "verify_count": 0,
  "seal_count": 0,
  "rework_count": 0,
  "protected_change_count": 0
}
```

新进程无法从有效 `session_ledger` 恢复 Seal 时，状态进入 `TRACT_ON`（等价于 INIT 的权限），且正式验证必须返回 Harness 自有的 `FAIL_CLOSE`，直到完成一次显式封口。Harness 不得因为重启而静默放行。若 ledger 损坏、哈希链断裂或 Seal 校验失败，也必须保持 fail closed。

### 2.1 `TRACT_ON` 契约态

用于编写或修订契约、行为规格和方言。

- 允许写入受保护资产集。
- 禁止写入业务代码、测试、CI 和构建脚本。
- 允许 `tract lint`、`tract check --dry-run` 和可选的对抗式自查。
- 禁止正式 workload 验证交付。

### 2.2 `TRACT_OFF` 实现态

用于实现业务代码、埋点采集器和测试。

- 允许写入受保护资产集之外的项目文件。
- 禁止写入、删除、移动或重命名受保护资产。
- 允许完整验证闭环。
- 任何契约改动都必须先走返工申请并得到人工批准。

默认关闭草稿期自动解锁。若产品确实需要草稿宽松档，它只能作为显式配置，而且只允许在任何一次正式验证之前使用。一旦发生过 `FAIL` 或 `INSUF`，后续解锁必须人工批准。

## 3. 受保护资产集

Harness 必须统一保护所有会影响裁决结果的声明式文件：

1. 契约目录及其子目录中的 `*.tract.yaml`。
2. 契约目录及其子目录中的 `*.behavior.yaml`。
3. 配置的 `dialect_dir` 及其子目录中的所有 `*.yaml`。

未配置方言目录时，方言保护集合为空。`contracts_dir` 和 `dialect_dir` 必须位于仓库根目录内，目录本身、其祖先路径和匹配文件都不得通过符号链接逃逸。普通契约目录同样应拒绝符号链接文件和目录。

路径统一为相对于仓库根目录的 POSIX 路径。扫描不能把无关的 JSON、Markdown 或其他源码纳入 Seal。

## 4. Manifest Seal

### 4.1 确定性算法

封口和验签必须使用完全相同的扫描算法：

1. 枚举受保护资产集中的全部匹配文件。
2. 转换成仓库相对 POSIX 路径。
3. 按路径的 UTF-8 字节序升序排序。
4. 对每个文件按原始字节计算小写十六进制 SHA-256。
5. 为每个文件生成一行：

   ```text
   <posix_rel_path>\0<file_sha256>\n
   ```

6. 对上述清单文本整体计算 SHA-256，结果命名为 `manifest_sha256`。

该结果同时覆盖内容修改、删除、移动、新增契约和方言篡改。Harness 应保留文件级摘要，以便在失败时返回 `added`、`removed`、`changed` 列表。

### 4.2 存储与丢失

Seal 和会话计数不得写回仓库。OMP 适配器把它们放在仓库外的 append-only JSONL `session_ledger` 中，优先使用 `$XDG_STATE_HOME/tract-harness/<repo-hash>/<session-hash>.jsonl`（未设置时使用用户状态目录）。每条记录包含递增 `seq` 和前一条记录原始 JSON 行的 `prev_entry_sha256`，记录 `seal`、`rework` 和 `verify` 事件。`seal` 事件保存文件级摘要和 `manifest_sha256`，因此会话重启时可以从头重放并恢复模式、最新 Seal 和计数器。

适配器必须在读取或追加前校验 JSON、序号、哈希链和 Seal 内容。空文件、损坏 JSON、链断裂、无效 Seal 或不一致的 Manifest 都必须 fail closed；不得静默创建新状态覆盖旧台账。会话恢复时必须立即重新计算当前工作区 Manifest；如果它不等于恢复出的最新 Seal，`session_start`、所有写工具和正式验证都必须进入 fail closed。`IMPLEMENTATION → CONTRACT_EDIT` 前也必须重新计算当前工作区 Manifest，并要求它等于最新 Seal；发现漂移时拒绝批准并保持 fail closed。文件工具守卫也必须保护 ledger 路径，避免普通写工具覆盖台账。

## 5. 状态流转

```text
INIT / TRACT_ON
  └─ tract-start-implementation / tract-seal：lint + check --dry-run 全绿
       └─ 计算并锁定 Manifest Seal
            └─ TRACT_OFF
                 ├─ verify：验签 → workload → 二次验签 → check
                 └─ 返工申请 → 人工批准 → TRACT_ON
```

### 5.1 正向封口

`tract-start-implementation`（另提供语义相同的 `tract-seal`）必须按顺序执行：

1. 对全部行为规格执行 `tract lint`，包括 `behavior_ref` 所需的文件。
2. 对全部可执行契约执行 `tract check --dry-run`，带上配置的 `dialect_dir`。
3. 任一预检失败时保持 `TRACT_ON`，不计算 Seal。
4. 预检通过后计算并保存 Seal，切换到 `TRACT_OFF`。
5. 若已有上一次 Seal，向人类展示本次与上次文件级 Manifest 的 added/removed/changed diff。

### 5.2 逆向返工

在 `TRACT_OFF` 中，Agent 只能提交返工申请，不得自行切回 `TRACT_ON`。申请固定包含：

1. 触发依据，规则 ID、失败诊断或需求变更点。
2. 归因说明，为什么问题属于契约/方言定义，而不是业务实现违约。
3. 拟改范围，文件和要修改的核心条款。

人工批准后，Harness 才能切回 `TRACT_ON`。再次封口时必须展示相对于上一次封口的契约 diff。

Harness 适配器应声明它如何识别人类批准。如果底层 Agent API 无法区分用户 UI 命令和模型发出的同名命令，适配器不能声称拥有密码学意义上的 human-only 保证。OMP 扩展把 `/tract-approve-contract-change` 作为操作员命令，同时向 Agent 暴露 `tract_request_contract_change`。验证工具仍可由 Agent 自动调用，返工申请可以由 Agent 自动提交，实际解锁需要经过适配器声明的高摩擦批准路径。旧的 `/tract-off`、`/tract-on` 和 `/tract-edit` 命令不再注册，避免把兼容名称误当作当前接口。

## 6. 写操作守卫

Harness 应在 `write`、`edit`、`patch`、`delete`、`move`、`rename` 等文件工具执行前检查所有目标路径：

- `TRACT_ON` 只放行受保护资产写入，且 ledger 路径始终受保护。
- `TRACT_OFF` 只放行非受保护资产写入。
- 越界写入立即阻断，并返回当前模式、目标文件和合法操作提示。

该守卫是软拦截。由于 Agent 通常仍拥有 shell 权限，Harness 必须把 Manifest 验签作为正式验证的硬底线。

## 7. 验证闭环

`TRACT_OFF` 中的正式验证必须严格按以下顺序执行：

1. **前置验签**。没有 Seal、Seal 丢失或 Manifest 不一致时立即返回 `FAIL_CLOSE`，列出 `added`、`removed`、`changed` 文件，不运行 workload 和 Tract。
2. **隔离录制**。创建本次运行独立的临时证据目录，并通过环境变量向 workload 提供目录和 JSONL 路径。
3. **workload 运行**。使用 Harness 接收的 `cmd`，其次使用 `TRACT_RUN_CMD`，最后才使用项目适配器的明确默认值。
4. **后置验签**。workload 完成后、解析证据和调用 `tract check` 前重新计算 Manifest。若 shell 在录制期间改动了契约或方言，返回 `FAIL_CLOSE`，保留证据目录且不执行裁决。`FAIL_CLOSE` 优先于同一轮发现的 workload、JSONL 或 Tract 错误。
5. **证据检查**。检查 JSONL 是否存在、非空且每行合法。证据损坏属于 Harness/Tract 错误，必须保留目录。
6. **Tract 裁决**。运行 `tract check`。`--src-hygiene` 和 `tract coverage` 只有在项目适配器显式配置时才加入，v0.1 默认不猜测其参数，也不强制覆盖率。
7. **清理策略**。只有 workload 退出码为 0 且 Tract 裁决为 PASS 时清理临时目录。其他所有失败都保留目录并返回路径。

### 7.1 退出码路由

| 结果 | Harness 语义 | Agent 下一步 |
| --- | --- | --- |
| `FAIL_CLOSE` | Seal 丢失或资产篡改 | 停止，交由人类核对 diff 并恢复或重新封口 |
| workload 非零 | 编译失败或测试进程崩溃 | 保持 `TRACT_OFF`，读取日志和证据修复实现 |
| Tract `0` | PASS | 验证完成，可交付 |
| Tract `1` | 规则违约 | 保持 `TRACT_OFF`，按诊断修复业务实现 |
| Tract `2` | 证据不足或覆盖缺口 | 保持 `TRACT_OFF`，补埋点或补测试 |
| Tract `3` | 配置或证据卫生错误 | 保持 `TRACT_OFF`，修复采集器、命令或配置 |

`FAIL_CLOSE` 是 Harness 自有状态，不应伪装成 Tract 的 exit 3。若 workload 非零且后续 Tract 也返回失败，Harness 应优先报告 workload 失败并保留两个来源的摘要；若后置验签失配，则始终优先报告 `FAIL_CLOSE`。

## 8. 最小适配原语

任何 Harness 只需要提供以下五类能力：

1. 会话内模式和 Seal 状态。
2. 受保护路径匹配和确定性 Manifest 计算。
3. 写操作守卫。
4. `tract-start-implementation` / `tract-seal` 封口和人工批准后的 `tract-approve-contract-change`。
5. 受保护的验证入口，包含验签、隔离 workload、Tract 裁决、证据保留和结构化结果。

红队提示、图形界面、通知和 Agent 具体命令名称均属于适配器体验层，不属于 Tract 协议。

## 9. 安全边界

Tract Mode 不是沙箱。拥有 shell 权限的 Agent 仍可能伪造测试或 JSONL，也可能直接编辑仓库外的状态文件；session ledger 主要阻止正常流程中的漂移、状态丢失和静默洗掉历史，不能约束恶意或绕过 Harness 的 `bash` 编辑。独立 CI 必须在干净工作树上复验。红队审查只能提供契约改写建议，不能替代 `tract check`，也不得自动改写契约。

该规范的目标是阻止常规实现流程中顺手放宽契约，并让返工原因、篡改文件和证据路径可见。它不解决架构设计质量，也不保证测试已经覆盖所有未知输入。
