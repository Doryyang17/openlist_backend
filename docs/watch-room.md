# 一起看 · 房间接口

房主在普通视频播放页建房，朋友通过邀请，用自己的账号观看同一文件。建房和入房沿用 OpenList 文件列表的视频分类；每位成员的浏览器都需要能原生直放并拖动进度。房间只传输状态，每个客户端沿用原有取流链路。单进程内存，至多六个席位，重启后重新建房。

所有请求使用常规 Authorization，并带上标签页通过安全随机源生成的 32 位小写十六进制 `X-Watch-Session`。它与当前账号共同标识此控制端，勿放进链接、日志或媒体请求。房主为一次建房分配单独的控制会话，仅保存在创建页面的内存中；复制页面按观众身份加入。真正离页时，可暂存原会话用于补发该房间的 leave，不用它重新 join。观众正常刷新时沿用原席位，即使房间已满；复制观众标签则须申请新席位，任一标签退出只释放自己的席位。邀请只包含房间 ID。请求前缀为 `/api/watch-room`。

| 方法 | 输入 | 行为 |
|---|---|---|
| POST /create | path, password?, position, playing, duration | 以当前播放位置（秒）开房，同控制端对同文件重复建房返回原房。 |
| POST /join | room, password? | 重查本人的根目录、目录读取权限/隐藏项、密码及文件。成功后才占位；同一观众会话重复准入会返回最新快照，不重复占位。房主确认刷新属于解散，不应再用 join 续回旧房。 |
| GET /state | room（查询参数） | 仅成员可读，续租观众席位，不解析网盘链接。 |
| POST /update | room, seq, position, playing, heartbeat | 仅房主可用。序号取大于已确认 seq 的正整数。离散控制立即上报，心跳每五秒一次。拖动期间用已公布的播放时间线续租，松手才提交新位置；过期或重复序号不会倒放时间线。 |
| POST /leave | room | 房主结束房间，观众只释放自己的席位；重复退出成功。 |

使用站点标准业务响应。除退出外，成功数据含 room、role、position、playing、waiting、revision、seq、members。position 为服务器生成快照时的秒数；revision 只因控制指令或播放状态改变而增长，不能据此跳过所有同版本心跳。create/join 额外返回当前账号视角的 path；各端使用自己的文件接口读取。不要广播房主的 raw_url、签名或目录密码。

房主在本站确认切换路径时，客户端先调用 leave，服务端确认后才继续导航。整页刷新与关闭由浏览器确认，页面实际离开时发送同一鉴权请求；未送达的异常离线保留租约兜底。切后台和观众退出不关闭房间。

典型业务错误：forbidden、password_required、not_member、room_full、room_closed、unsupported_file、room_limit。服务端按请求时刻冻结失联十五秒的房主时间线；满六十秒关闭房间或回收离线观众席位。按文件路径绑定；同路径内容发生外部替换时应重新开房。

检查：`go test -p 1 -tags=jsoniter ./server/handles -run TestWatchRoom`。
