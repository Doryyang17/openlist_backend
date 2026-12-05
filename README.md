# OpenList 定制版 · 后端

为[定制前端](https://github.com/Doryyang17/openlist_front)提供文件服务、账号数据和全站设置。前后端独立构建；纯界面更新可以沿用已验收的后端。

[迭代记录](CHANGELOG.md) · [本地开发与联调](LOCAL_DEVELOPMENT.md) · [上游中文说明](README/README_cn.md)

## 定制接口

- **[一起看](docs/watch-room.md)**：按 OpenList 的视频分类建房，同步播放、暂停和进度；成员分别通过自己的账号取流。

- **[账号收藏](docs/favorites.md)**（`/api/favorites` v1）：收藏文件或目录、筛选和分页查询。收藏按路径保存，打开时重新校验权限。
- **[视频观看历史](docs/watch-history.md)**（`/api/watch_history` v1）：按账号保存进度，支持跨设备续播；旧会话不能覆盖较新的记录。
- **[小说阅读进度](docs/reading-progress.md)**：同一账号跨设备续读 TXT，随业务主库一起备份。
- **文件夹排序**（`/api/folder-sort`）：登录后按账号和目录保存名称、大小或修改时间的排列方向。恢复默认只清除该目录的偏好。
- **全站皮肤**：管理员通过 `site_skin` 选择默认皮肤或「边栏双境」。访客和登录用户通过 `/api/public/settings` 读取同一设置。

## 开发与配套

Go 工具链见 [go.mod](go.mod)，源码编译、隔离测试与上游同步见[开发说明](LOCAL_DEVELOPMENT.md)。构建定制产品时要明确指定配套前端产物：仓库自带的上游 Docker 构建默认下载官方前端。收藏迁移的自动化验证使用 SQLite；MySQL 和 PostgreSQL 尚未验收。

基于 [OpenList](https://github.com/OpenListTeam/OpenList)，保留上游 Go 模块路径，遵循 [AGPL-3.0](LICENSE)。感谢 OpenList 团队、原 AList 作者及贡献者。参见[贡献指南](CONTRIBUTING.md)与[行为准则](CODE_OF_CONDUCT.md)。
