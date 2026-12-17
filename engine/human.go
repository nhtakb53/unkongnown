package engine

import (
	"math"
	"math/rand/v2"
	"sync"
	"time"
)

// 사람 같은 입력 타이밍과 마우스 궤적을 만듭니다.
//
// # 왜 필요한가
//
// 기본 상태의 엔진은 좌표로 순간이동해 클릭하고, 9글자를 5밀리초에 칩니다.
// 4층 계측(internal/behavior)으로 재보면 21개 지표 중 19개가 사람 범위
// 밖이었고, 키 누름 시간은 −19σ였습니다.
//
// # 분포 파라미터의 출처
//
// 아래 기본값은 실제 사람 조작 3회에서 측정한 것입니다. 다만 기기와 습관에
// 따라 크게 달라지므로 — 마우스냐 트랙패드냐만으로도 달라집니다 — 자기
// 환경에서 다시 재는 편이 낫습니다.
//
//	make behavior-golden N=01   (여러 번 반복)
//	unkongnown behavior testdata/golden/behavior <대상>
//
// # 재현성
//
// 랜덤화는 테스트의 결정성과 충돌합니다. Seed를 주면 같은 조작이 같은
// 타이밍·궤적으로 재현되므로, 실패한 테스트를 그 시드로 다시 돌릴 수 있습니다.

// Dist는 로그정규 분포입니다.
//
// 정규분포가 아닌 이유는 사람의 키 간격이 한쪽으로 치우쳐 있기 때문입니다.
// 대부분 빠르게 치다가 가끔 길게 멈칫하는데(다음 글자를 생각하거나 손을
// 옮기거나), 그래서 표준편차가 평균에 맞먹습니다. 실측에서도 간격 평균이
// 129~170ms인데 표준편차가 102~183ms였습니다. 정규분포로는 음수가 나와서
// 표현할 수 없는 모양입니다.
type Dist struct {
	Mean   float64 // 목표 평균 (ms)
	StdDev float64 // 목표 표준편차 (ms)
	Min    float64 // 하한 (ms). 0이면 제한 없음
}

// sample은 분포에서 값을 하나 뽑아 시간으로 돌려줍니다 (단위 ms).
func (d Dist) sample(rng *rand.Rand) time.Duration {
	return time.Duration(d.sampleValue(rng) * float64(time.Millisecond))
}

// sampleValue는 분포에서 값을 하나 뽑습니다. 단위는 호출자가 정합니다.
func (d Dist) sampleValue(rng *rand.Rand) float64 {
	v := d.Mean
	if d.Mean > 0 && d.StdDev > 0 {
		// 목표 평균·표준편차를 갖는 로그정규의 모수를 역산합니다.
		variance := math.Log(1 + (d.StdDev*d.StdDev)/(d.Mean*d.Mean))
		sigma := math.Sqrt(variance)
		mu := math.Log(d.Mean) - variance/2
		v = math.Exp(mu + sigma*rng.NormFloat64())
	}
	if v < d.Min {
		v = d.Min
	}
	return v
}

// HumanProfile은 사람 같은 입력의 타이밍 분포 묶음입니다.
type HumanProfile struct {
	// KeyInterval은 키를 누르는 시점 사이의 간격입니다.
	KeyInterval Dist
	// KeyDwell은 키를 누르고 있는 시간입니다.
	KeyDwell Dist
	// ClickDwell은 마우스 버튼을 누르고 있는 시간입니다.
	ClickDwell Dist

	// MoveStep은 mousemove 이벤트 사이의 간격입니다.
	// 브라우저는 움직이는 동안 대략 8~16ms마다 이벤트를 냅니다.
	MoveStep Dist

	// CurveRatio는 경로가 직선에서 얼마나 벗어나는지입니다.
	// 시간이 아니라 이동 거리에 대한 비율이며, 0이면 완전한 직선입니다.
	CurveRatio Dist

	// OvershootChance는 목표를 지나쳤다가 되돌아올 확률입니다 (0~1).
	// 사람은 목표에 한 번에 정확히 멈추지 못합니다.
	OvershootChance float64

	// ThinkTime은 동작 사이에 두는 간격입니다.
	//
	// 사람은 클릭하고 곧바로 다음 동작으로 넘어가지 않습니다. 읽고,
	// 판단하고, 손을 옮깁니다. 엔진은 1초 만에 할 일을 끝내는데 사람은
	// 같은 작업에 7초 넘게 씁니다 — 계측에서 가장 크게 벌어지는 항목입니다.
	ThinkTime Dist

	// GlanceTime은 이미 정한 것을 실행하기까지의 간격입니다.
	//
	// ThinkTime과 나눈 이유는 실측 때문입니다. 사람 세션 표본 5개를
	// 구간별로 쪼개 보니 두 모드가 뚜렷했습니다.
	//
	//	읽고 판단하는 구간   평균 2982ms  편차 1502ms  (넓게 퍼짐)
	//	클릭만 하는 구간     평균  704ms  편차  128ms  (거의 일정)
	//
	// 편차 자체가 정보입니다. 사람은 결정할 것이 남았을 때만 흔들리고,
	// 이미 정한 링크를 누를 때는 놀랍도록 일정합니다. 한 분포로는 이
	// 구조를 표현할 수 없어서, 어느 쪽인지는 호출자가 정합니다.
	GlanceTime Dist

	// IdleStep은 생각하는 동안 커서를 흘리는 간격입니다.
	IdleStep Dist

	// IdleDriftPx는 생각하는 동안 커서가 흘러가는 한 걸음의 폭(픽셀)입니다.
	//
	// 사람은 가만히 있어도 손이 마우스 위에 얹혀 있어 커서가 미세하게
	// 움직입니다. 이 움직임이 mousemove 간격과 멈춤 횟수를 만듭니다.
	IdleDriftPx float64

	// DriftMomentum은 흘러가는 방향이 얼마나 이어지는지입니다 (0~1).
	//
	// 매번 무작위 방향으로 튀면 방향 전환 횟수가 폭증합니다 (실측에서
	// 36회, 사람은 10~24회). 사람의 손은 관성이 있어 한동안 같은 쪽으로
	// 흘러갑니다. 1에 가까울수록 부드럽게 배회합니다.
	DriftMomentum float64

	// TremorPx는 각 점에 얹을 미세 떨림의 크기(픽셀)입니다.
	//
	// 사람 손은 완벽히 매끄럽게 움직이지 않습니다. 생리적 떨림 때문에
	// 진행 방향이 끊임없이 미세하게 흔들리고, 그것이 방향 전환 횟수로
	// 나타납니다. 떨림이 없으면 매끄러운 곡선 하나라 방향 전환이 0입니다.
	TremorPx float64
}

// DefaultProfile은 실제 사람 조작 3회에서 측정한 기본 분포입니다.
//
// 다시 강조하면 이 숫자는 특정 사람·특정 기기의 것입니다. 그대로 쓰기보다
// 자기 환경에서 재서 바꾸는 편이 낫습니다.
func DefaultProfile() HumanProfile {
	return HumanProfile{
		// 실측 범위: 평균 128.9~170.2, 표준편차 101.6~182.7
		//
		// 표준편차를 더 키워보았으나 역효과였습니다. 로그정규의 긴 오른쪽
		// 꼬리가 초 단위 멈춤을 만들어, 계측 페이지가 입력이 끝난 줄 알고
		// 타이핑 도중에 결과를 보내버렸습니다. 관측 편차가 목표보다 낮은
		// 것은 남겨둡니다 — 표본 3개짜리 범위를 상대로 ±1.7σ를 더 쫓는 것은
		// 노이즈 추격입니다.
		KeyInterval: Dist{Mean: 148, StdDev: 130, Min: 12},
		// 실측 범위: 평균 103.4~113.3, 표준편차 33.8~40.3
		//
		// 표본 5개 평균으로 재서 맞춘 값입니다. 한 번만 재면 표본이 20개
		// 남짓이라 평균이 ±20ms씩 흔들립니다.
		KeyDwell: Dist{Mean: 107, StdDev: 38, Min: 20},
		// 실측 범위: 평균 60.6~80.2
		//
		// 목표보다 낮게 잡습니다. 누름과 뗌 사이에 CDP 왕복이 한 번 들어가
		// 관측값이 20~25ms 늘어납니다.
		ClickDwell: Dist{Mean: 52, StdDev: 20, Min: 15},

		MoveStep:        Dist{Mean: 13, StdDev: 5, Min: 4},
		CurveRatio:      Dist{Mean: 0.14, StdDev: 0.07, Min: 0.01},
		OvershootChance: 0.35,
		TremorPx:        1.4,

		// 실측: 사람 세션이 5.8~7.7초, 엔진은 1.0초.
		ThinkTime: Dist{Mean: 1400, StdDev: 900, Min: 250},

		// 사람 세션 표본 5개에서 잰 값입니다(평균 704, 편차 128).
		// 표본이 적고 흐름 하나에서만 쟀으므로 출발점으로 봐야 합니다.
		GlanceTime: Dist{Mean: 704, StdDev: 128, Min: 350},
		// 사람의 mousemove 간격은 대부분 100ms 미만입니다. 평균을 100 근처에
		// 두면 절반이 "멈춤"으로 세어져 멈춤 횟수가 폭증합니다.
		IdleStep: Dist{Mean: 58, StdDev: 24, Min: 16},
		// 관성이 있어 실제 변위는 보폭보다 작습니다. 9로 두었더니 경로
		// 길이가 사람의 1/4, 중앙 속도가 1/2에 그쳤습니다.
		IdleDriftPx:   40,
		DriftMomentum: 0.82,
	}
}

// humanizer는 시드된 난수원과 프로필을 묶습니다.
// 여러 goroutine에서 세션을 쓸 수 있으므로 난수원을 잠급니다.
type humanizer struct {
	profile HumanProfile

	mu  sync.Mutex
	rng *rand.Rand

	// 배회 속도. 관성을 주기 위해 걸음마다 이어집니다.
	driftVX, driftVY float64
}

// driftStep은 배회의 다음 변위를 돌려줍니다.
//
// 매번 새 방향을 뽑는 대신 이전 속도를 대부분 유지합니다. 그래서 궤적이
// 부드럽게 굽이치고, 방향 전환이 사람 수준으로 유지됩니다.
func (h *humanizer) driftStep() (float64, float64) {
	h.mu.Lock()
	defer h.mu.Unlock()

	m := h.profile.DriftMomentum
	step := h.profile.IdleDriftPx
	h.driftVX = h.driftVX*m + (h.rng.Float64()*2-1)*step*(1-m)
	h.driftVY = h.driftVY*m + (h.rng.Float64()*2-1)*step*(1-m)
	return h.driftVX, h.driftVY
}

func newHumanizer(profile HumanProfile, seed int64) *humanizer {
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return &humanizer{
		profile: profile,
		rng:     rand.New(rand.NewPCG(uint64(seed), uint64(seed)>>32^0x9e3779b9)),
	}
}

func (h *humanizer) dur(d Dist) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return d.sample(h.rng)
}

// value는 분포에서 단위 없는 값을 뽑습니다 (비율 등에 씁니다).
func (h *humanizer) value(d Dist) float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return d.sampleValue(h.rng)
}

func (h *humanizer) float() float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.rng.Float64()
}

// step은 궤적의 한 점입니다.
type step struct {
	Point
	Delay time.Duration // 이 점을 보내기 전에 기다릴 시간
}

// path는 from에서 to까지의 사람 같은 마우스 궤적을 만듭니다.
//
// 세 가지를 넣습니다.
//
//	곡률    직선이 아니라 옆으로 휘어 갑니다. 손목과 팔의 회전 때문에
//	        사람의 궤적은 활 모양이 됩니다.
//	가감속  최소 저크(minimum-jerk) 프로파일로 시작과 끝에서 느리고
//	        중간에서 빠릅니다. 등속 이동은 기계의 특징입니다.
//	오버슈트 일정 확률로 목표를 지나쳤다가 되돌아옵니다. 사람은 한 번에
//	        정확히 멈추지 못하고 보정 동작을 합니다.
func (h *humanizer) path(from, to Point) []step {
	dist := math.Hypot(to.X-from.X, to.Y-from.Y)
	if dist < 1 {
		return []step{{Point: to, Delay: h.dur(h.profile.MoveStep)}}
	}

	// 오버슈트를 넣으면 목표 너머의 한 점을 먼저 찍고 되돌아옵니다.
	if h.float() < h.profile.OvershootChance {
		over := h.overshootPoint(from, to, dist)
		out := h.arc(from, over, dist)
		return append(out, h.arc(over, to, math.Hypot(to.X-over.X, to.Y-over.Y))...)
	}
	return h.arc(from, to, dist)
}

// overshootPoint는 목표를 살짝 지나친 지점을 고릅니다.
func (h *humanizer) overshootPoint(from, to Point, dist float64) Point {
	// 거리의 2~8% 정도 지나칩니다. 너무 크면 부자연스럽습니다.
	ratio := 0.02 + h.float()*0.06
	ux := (to.X - from.X) / dist
	uy := (to.Y - from.Y) / dist
	return Point{X: to.X + ux*dist*ratio, Y: to.Y + uy*dist*ratio}
}

// arc는 한 구간의 곡선 궤적을 점 목록으로 만듭니다.
func (h *humanizer) arc(from, to Point, dist float64) []step {
	// 거리에 비례해 점 개수를 정합니다. 짧은 이동에 점 60개는 부자연스럽고,
	// 긴 이동에 점 5개는 순간이동처럼 보입니다.
	//
	// 나눗수는 실측으로 맞췄습니다. 9로 두면 이벤트가 41개 남짓 나와
	// 사람 하한(43)에 살짝 못 미쳤습니다.
	n := int(dist / 7)
	n = max(min(n, 56), 6)

	// 제어점을 진행 방향의 수직으로 밀어 곡선을 만듭니다.
	ratio := h.value(h.profile.CurveRatio)
	side := 1.0
	if h.float() < 0.5 {
		side = -1
	}
	mx := (from.X + to.X) / 2
	my := (from.Y + to.Y) / 2
	// 수직 벡터.
	nx := -(to.Y - from.Y) / dist
	ny := (to.X - from.X) / dist
	ctrl := Point{X: mx + nx*dist*ratio*side, Y: my + ny*dist*ratio*side}

	out := make([]step, 0, n)
	for i := 1; i <= n; i++ {
		// 최소 저크 프로파일: 시작과 끝에서 속도가 0에 수렴합니다.
		u := float64(i) / float64(n)
		t := minJerk(u)

		// 2차 베지어.
		inv := 1 - t
		x := inv*inv*from.X + 2*inv*t*ctrl.X + t*t*to.X
		y := inv*inv*from.Y + 2*inv*t*ctrl.Y + t*t*to.Y

		// 미세 떨림. 마지막 점에는 넣지 않습니다 — 목표를 정확히
		// 찍어야 의도한 요소가 눌립니다.
		if t := h.profile.TremorPx; t > 0 && i < n {
			x += (h.float()*2 - 1) * t
			y += (h.float()*2 - 1) * t
		}

		out = append(out, step{
			Point: Point{X: x, Y: y},
			Delay: h.dur(h.profile.MoveStep),
		})
	}
	// 마지막 점은 정확히 목표여야 합니다. 베지어 오차로 빗나가면 안 됩니다.
	out[len(out)-1].Point = to
	return out
}

// minJerk는 최소 저크 위치 프로파일입니다.
//
//	s(t) = 10t³ − 15t⁴ + 6t⁵
//
// 사람의 팔 뻗기 동작이 이 곡선에 가깝다는 것이 운동학 연구의 결과입니다.
// 등속 직선 운동과 달리 시작·끝에서 속도와 가속도가 0입니다.
func minJerk(t float64) float64 {
	t3 := t * t * t
	return t3 * (10 - 15*t + 6*t*t)
}
