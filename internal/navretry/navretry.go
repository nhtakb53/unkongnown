// Package navretry는 우리 계측 서버로 가는 이동이 한 번 튀었을 때
// 다시 걸지 판단합니다.
//
// # 왜 계측에서만 쓰는가
//
// 상대가 우리가 방금 띄운 서버이기 때문입니다. 멀쩡한 것이 확인된
// 상대이고, 부하가 걸린 러너에서 연결 하나가 끊기는 것은 계측 대상의
// 성질이 아니라 기계 사정입니다.
//
// 제품 코드에는 넣지 않습니다. 남의 서버가 연결을 끊는 것은 진짜
// 실패이고, 그것까지 다시 걸면 실패를 늦게 알리기만 합니다.
//
// # 왜 패키지로 뺐는가
//
// 부르는 곳이 둘입니다(engine, internal/session). 처음에는 engine 안에만
// 뒀는데, 같은 실패가 session 쪽에서 나면서 그물이 한쪽에만 있는 것이
// 드러났습니다. 두 벌로 두면 목록이 갈라집니다.
package navretry

import "strings"

// transient는 한 번 튈 수 있는 연결 오류입니다.
//
// ERR_CONNECTION_REFUSED는 넣지 않습니다. 그것은 서버가 안 떠 있다는
// 뜻이고, 우리가 띄운 서버가 안 떠 있으면 그건 진짜 결함입니다.
var transient = []string{
	"ERR_CONNECTION_CLOSED",
	"ERR_CONNECTION_RESET",
	"ERR_EMPTY_RESPONSE",
	"ERR_SOCKET_NOT_CONNECTED",
}

// IsTransient는 다시 걸어 볼 만한 오류인지 봅니다.
func IsTransient(text string) bool {
	for _, e := range transient {
		if strings.Contains(text, e) {
			return true
		}
	}
	return false
}

// Do는 nav를 부르고, 일시적 연결 오류면 한 번만 더 부릅니다.
//
// 다시 걸기 전에 note로 알립니다. 조용히 다시 걸면 이 그물에 진짜
// 회귀가 걸려도 초록불이 뜹니다.
//
// 두 번째도 실패하면 그 오류를 그대로 돌려줍니다 — 두 번 연속이면
// 기계 사정이 아닙니다.
func Do(nav func() error, note func(error)) error {
	err := nav()
	if err == nil || !IsTransient(err.Error()) {
		return err
	}
	note(err)
	return nav()
}
