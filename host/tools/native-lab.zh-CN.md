[English](native-lab.md) · [Deutsch](native-lab.de.md) · **简体中文**

# Native Runtime Lab（仅限 DEV）

请使用一个可以丢弃的、已注册的开发实例。该实验室与生产数据隔离，并使用现有的 DinD 运行时及其规范的管理器。在解压后的源代码根目录中（主机上需要 Go 和 Docker）：

```bash
bash host/tools/native-lab.sh INSTANCE rebuild
bash host/tools/native-lab.sh INSTANCE start firefox
bash host/tools/native-lab.sh INSTANCE ui
```

打开输出的私有回环 URL，即可自动重新连接到一个已就绪的现有会话。如果没有安装凭据，或者缺少当前图形所需的字体依赖，首次启动会安装 Firefox。只重新构建管理器之后，只要管理器确认上一个不可变的 APK 修订版有效，`start` 就会继续使用它；不会重复安装软件包，也不以引擎测试为前提。当已安装的根不再满足当前要求时，仍可使用显式的 `install firefox` 重新安装软件包。不要通过重置或丢弃配置文件来修复应用启动问题。

出现故障时使用 `logs`，使用 `stop firefox` 终止自己的会话，使用 `status` 查看运行时状态。显式诊断仍可通过 `test engine`、`test apk-resolve`、`test graphics`、`test limits`、`test recovery` 和 `test all` 使用；它们不是正常启动的前提条件。

原生应用容器没有 CPU 或内存限制。Native Lab 也不设置任务或 I/O 配额。当已注册的 DinD 出站防护（Egress guard）就绪时，实验室会使用现有的原生网关，并配有其专属的、隔离的 DEV 控制卷。仅限 root 的实验室对端会为确切的 Firefox 会话持有现有的、可续期的网关租约。不会共享任何生产网关权限；也不会为原生应用容器添加直接的网络接口。如果防护或连接不可用，Firefox 保持离线，终端会报告 NATIVE_LAB_EGRESS_OFFLINE。NATIVE_LAB_EGRESS_ATTACHED 只确认管理器已建立连接，并不代表网页已成功加载。现有的产品出站策略保持不变。软件包由生产管理器根据已签名的 Alpine 索引进行选择和校验。第一帧 RFB 图像需要一个合成器窗口；输入、互联网和 Workspace 集成需要在实际目标主机上验证。本地的能力 URL 和 RFB 流不得共享。不会发布任何 VNC 端口。`reset` 是显式操作，并且只对经过验证的实验室具有破坏性。

Firefox 自身的标题栏控件会在私有会话覆盖层中按照标准的 Linux 策略交由 Sway 处理。已发布的软件包根和持久化的配置文件不会被修改。WayVNC 会单独发送光标形状，而不是在帧缓冲中再绘制第二个指针。实验室界面只构建一次其本地命令行工具；尺寸调整会被合并，由 Sway 确认，并在已连接的 RFB 客户端上观察到。启动仍需要真正的第一帧。尺寸调整失败时，现在会报告一个有限的管理器阶段代码，而不是不明确的 503。真实的窗口控件、光标形状、尺寸调整和公共网络访问必须在目标 Docker 主机上验证。

在执行 `rebuild` 时，Native Lab 会从当前源代码独立构建其出站代理。这个独立的代理运行在现有的、经过验证的 DinD 防护的网络命名空间中，并使用一个仅供实验室使用的私有套接字和一个只读的网关挂载。生产防护仍负责防火墙和路由策略。其最初的运行代次是固定的；一旦丢失或被替换，实验室传输就会关闭，监督程序会重新连接到一个经过验证的新代次。不需要常规的 Nelvi 更新、替换生产代理或新的防火墙。在线使用仍需要一个现有的、健康的受管 DinD 防护；缺少防护基础设施时会以关闭方式失败并进入离线模式。`reset` 也会停止仅供实验室使用的代理。历史证据字段 `budgetRejected` 仍可读取，但对于新创建的范围其值为零。

## Native Graphics R3 测试夹具（与 VNC 并行）

在现有的本地实验室界面中，使用 **NGS / GPU testen**，并选择 Auto、WebGPU、WebGL2 或 Canvas 2D。首次运行会构建 Go 协议向量，并使用现有的 TypeScript 编译器（`src/node_modules/.bin/tsc` 或 PATH 中的 `tsc`）编译现有的共享 NGW TypeScript 源代码。在 Linux 上，它还会运行现有的 NWC Unix 套接字回归测试。该测试夹具会检查浏览器在完整帧和局部更新帧上的实际渲染目标、两个 NGS 确认（ACK），以及跨语言的 NGS、RTC 分片和 PCM 协议向量。后端明确不可用或像素不正确都会报告为失败。回读使用 Canvas 2D 的 `getImageData`、带行顺序规范化的 WebGL2 `readPixels`，或在渲染提交中使用带行填充和通道顺序规范化的 WebGPU `copyTextureToBuffer`。不允许任何比较容差或用解码后的图像替代；这不是对屏幕合成器的截取。实验室会输出其版本，并拒绝不同版本的源代码或已编译的 NGW 模块。请打开启动时输出的新的本地 URL，而不是以前的实验室标签页。生成的文件是私有的临时构建产物，而不是发布输入。这既不是与原生应用容器的实时 NGS 连接，也不是 Firefox/NWC 的切换，更不能证明存在物理 GPU。VNC 会话保持不变。

## NGW 实时传输（本地 Pion RTC 工作状态）

使用 `start firefox-ngs` 启动 Firefox 并打开 `ui`。现有本地实验室界面的构建现在会通过常规的 Go 模块校验和验证，自动解析其固定的 Pion WebRTC/ICE Go 模块。受能力保护的本地 NGS 连接会在 NGW 提供时尝试纯数据 RTC。它会创建三个固定的、协商好的 DataChannel，将控制和元数据保留在 WebSocket 上，并且绝不会把 SDP 或候选（candidate）数据转发给管理器。私有的 NGS 跳段保持有序。Core 会转发管理器真实的屏障（fence）和控制结果，并保留元数据和首帧确认的关卡。在 RTC 明确失败时，NGW 会创建一个新的、仅使用 WS 的连接；在回收旧子进程期间，实验室准入只允许一个有限的等待者，绝不允许同时存在两个处于控制状态的流。

实验室对端只使用 IPv4 回环（ICE-lite，无外部 STUN/TURN，无局域网或容器候选，无新的 Docker 端口）。无法建立本地 ICE 的浏览器会回退到 WebSocket。显示的传输方式反映的是实际确认的模式。带标记的集成测试使用两个真实的 Pion 对端；在实际执行之前，它并不能证明与 Firefox 或浏览器的互操作性。远程受管 RTC 入口、中继、NMS RTP/Opus/麦克风以及完整验收仍待完成。现有的 VNC 路径和 NGW 测试夹具保留其原有约定。

### 原生镜像构建失败

失败时，规范的镜像构建器会输出一条具体的、有限的诊断信息，以及其私有构建日志的路径。该文件会以 0600 模式自动创建在现有的 Native Lab 缓存目录中。它包含最多 32 MiB 的构建输出，如有截断，还会附上最后 64 KiB。成功的构建会删除其临时日志。分享之前请先检查该文件，因为 Docker 输出可能包含私人信息。常规的部署构建在现有的管理日志目录下使用相同的诊断机制。
