// Package enginea는 브라우저 없는 HTTP 경로입니다 (Engine A).
//
// Engine B는 진짜 Chrome을 몹니다. 지문은 완벽하지만 브라우저 프로세스가
// 필요하고, 페이지 하나에 수백 MB와 수백 ms가 듭니다. 요청 몇 개만
// 보내면 되는 일에는 과합니다.
//
// Engine A는 브라우저 없이 같은 0·1층 지문을 냅니다. Go 표준
// 클라이언트로는 안 됩니다 — JA4가 통째로 다릅니다.
package enginea
