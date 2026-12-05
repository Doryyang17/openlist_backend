# 一起看 · 房间接口

同一个邀请链接可连续观看不同视频。房主刷新播放器后回到原进度，浏览其他目录时房间保留。房主离线 15 秒后暂停时间线；离线满 24 小时回收房间。服务使用单进程内存，重启后房间失效。每房最多六席，包含房主，观众离线一分钟释放席位。

请求前缀为 `/api/watch-room`。所有调用使用本人账号的 Authorization 和 `X-Watch-Session`（安全随机生成的 32 位小写十六进制值）。邀请只包含房号。文件路径按本人的账号根目录换算，每次准入都检查本人对当前文件的访问权限和目录密码；客户端自行从文件接口取得播放地址与字幕。

| 方法 | 主要参数 | 行为 |
|---|---|---|
| POST /create | path、password?、position、duration、playing | 从当前进度创建房间；重复创建同片返回原房。 |
| POST /join | room、password?、resume_host? | 验证当前文件，返回本人视角的 path。同一会话重复加入复用席位。原房主账号可在房主离线进入等待后显式恢复控制。 |
| GET /state | room | 返回当前播放状态并续租观众席位。片源有更新时，旧席位收到 media_changed，需要重新准入。 |
| POST /update | room、media、seq、position、playing、heartbeat | 房主控制或续租。序号需大于已确认 seq；旧片源的控制请求被拒绝。 |
| POST /media | room、media、path、password?、duration、refresh | 房主提交当前 media 版本。换片从零秒暂停；刷新同片保留时间线并重新读取目录。有目录强刷权限时同时刷新存储端列表缓存。 |
| POST /leave | room | 观众释放自己的席位；房主确认结束时关闭房间。重复退出成功。 |

快照给出 room、role、media、position（秒）、playing、waiting、revision、seq 和 members。media 在成功换片或刷新时递增；revision 跟随播放控制变化。普通心跳每五秒一次，前台观众每秒查询；轮询不返回文件路径、取流地址或密码。对文件的校验在房间锁外执行，提交时再核对 media，避免在换片途中准入旧片。

原标签页的房主票据可随真实刷新交接。复制标签页、另开邀请按观众进入。原标签已关闭时，建房账号可以从原链接加入，等待状态出现后点「以房主身份返回」。

运行房间回归使用 `go test -p 1 -tags=jsoniter ./server/handles -run TestWatchRoom`。
