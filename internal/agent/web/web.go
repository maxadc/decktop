// P1 remote-web-prd §3.6(SPA 静态资源 go:embed)。
// 约束对照: 无 npm/CDN(纯静态); 红线4(页面本身不含数据, 数据只走 /api)。
// 当前为占位页(GWT-R3 可直开); 完整卡片墙/详情页在后续增量落地。
package web

import "embed"

//go:embed index.html style.css app.js favicon.ico
var staticFS embed.FS

// FS 返回内嵌静态资源根(交给 agent.New 作 staticFS)。
func FS() embed.FS { return staticFS }
