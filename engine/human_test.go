package engine

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/internal/browser"
)

// 궤적·타이밍 생성기는 브라우저 없이 검증할 수 있습니다.
// 실제 조작으로 재는 것(internal/behavior)과 달리 여기서는 생성기 자체의
// 성질을 봅니다.

// TestDistMatchesTargetMoments는 로그정규 표본이 목표 평균·표준편차를
// 실제로 재현하는지 확인합니다.
//
// 로그정규는 모수(mu, sigma)가 평균·표준편차와 다르므로 역산이 필요합니다.
// 역산이 틀리면 조용히 엉뚱한 분포가 나옵니다.
func TestDistMatchesTargetMoments(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 42)
	d := Dist{Mean: 150, StdDev: 60}

	const n = 20000
	vals := make([]float64, n)
	sum := 0.0
	for i := range n {
		v := h.value(d)
		vals[i] = v
		sum += v
	}
	mean := sum / n

	sq := 0.0
	for _, v := range vals {
		sq += (v - mean) * (v - mean)
	}
	std := math.Sqrt(sq / (n - 1))

	if math.Abs(mean-d.Mean)/d.Mean > 0.05 {
		t.Errorf("평균 = %.1f, want %.1f (±5%%)", mean, d.Mean)
	}
	if math.Abs(std-d.StdDev)/d.StdDev > 0.10 {
		t.Errorf("표준편차 = %.1f, want %.1f (±10%%)", std, d.StdDev)
	}
}

func TestDistRespectsMinimum(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 7)
	d := Dist{Mean: 10, StdDev: 40, Min: 5}

	for range 5000 {
		if v := h.value(d); v < d.Min {
			t.Fatalf("하한 아래 값이 나옴: %.3f < %.1f", v, d.Min)
		}
	}
}

// TestSeedIsReproducible은 같은 시드가 같은 궤적을 내는지 확인합니다.
//
// 랜덤화는 테스트의 결정성과 충돌합니다. 시드를 고정하면 실패한 테스트를
// 같은 조건으로 다시 돌릴 수 있어야 합니다.
func TestSeedIsReproducible(t *testing.T) {
	from, to := Point{X: 10, Y: 20}, Point{X: 400, Y: 300}

	a := newHumanizer(DefaultProfile(), 12345).path(from, to)
	b := newHumanizer(DefaultProfile(), 12345).path(from, to)

	if len(a) != len(b) {
		t.Fatalf("같은 시드인데 점 개수가 다름: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Point != b[i].Point || a[i].Delay != b[i].Delay {
			t.Fatalf("%d번째 점이 다름: %+v vs %+v", i, a[i], b[i])
		}
	}

	c := newHumanizer(DefaultProfile(), 999).path(from, to)
	if len(c) == len(a) && c[len(c)/2].Point == a[len(a)/2].Point {
		t.Error("다른 시드인데 궤적이 같음")
	}
}

// TestPathEndsExactlyAtTarget은 궤적의 마지막 점이 정확히 목표인지
// 확인합니다. 떨림이나 베지어 오차로 빗나가면 엉뚱한 요소가 눌립니다.
func TestPathEndsExactlyAtTarget(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 3)

	for range 200 {
		to := Point{X: h.float() * 1200, Y: h.float() * 800}
		steps := h.path(Point{X: 5, Y: 5}, to)
		last := steps[len(steps)-1].Point
		if last != to {
			t.Fatalf("마지막 점 %+v, want %+v", last, to)
		}
	}
}

// TestPathIsNotStraightLine은 궤적이 직선이 아닌지 확인합니다.
// 완벽한 직선은 효율 1.0으로 계측에 바로 잡힙니다.
func TestPathIsNotStraightLine(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 21)
	from, to := Point{X: 0, Y: 0}, Point{X: 600, Y: 400}

	steps := h.path(from, to)
	if len(steps) < 10 {
		t.Fatalf("점이 %d개뿐 — 순간이동에 가까움", len(steps))
	}

	// 경로 길이와 직선 거리를 비교합니다.
	pathLen := 0.0
	prev := from
	for _, s := range steps {
		pathLen += math.Hypot(s.X-prev.X, s.Y-prev.Y)
		prev = s.Point
	}
	straight := math.Hypot(to.X-from.X, to.Y-from.Y)
	efficiency := straight / pathLen

	if efficiency > 0.995 {
		t.Errorf("효율 %.4f — 사실상 직선입니다", efficiency)
	}
	if efficiency < 0.3 {
		t.Errorf("효율 %.4f — 목표까지 지나치게 돌아갑니다", efficiency)
	}
}

// TestPathHasDirectionChanges는 진행 방향이 흔들리는지 확인합니다.
// 매끄러운 곡선 하나만으로는 방향 전환이 0이라 계측에서 튑니다.
func TestPathHasDirectionChanges(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 5)
	steps := h.path(Point{X: 0, Y: 0}, Point{X: 500, Y: 350})

	turns := 0
	var prevAngle float64
	var have bool
	prev := Point{X: 0, Y: 0}
	for _, s := range steps {
		dx, dy := s.X-prev.X, s.Y-prev.Y
		prev = s.Point
		if math.Hypot(dx, dy) <= 0.5 {
			continue
		}
		angle := math.Atan2(dy, dx)
		if have {
			diff := math.Abs(angle - prevAngle)
			if diff > math.Pi {
				diff = 2*math.Pi - diff
			}
			if diff > math.Pi/4 {
				turns++
			}
		}
		prevAngle, have = angle, true
	}

	if turns == 0 {
		t.Error("방향 전환이 없음 — 떨림이 동작하지 않는 것으로 보임")
	}
}

func TestPathShortDistanceStillMoves(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 11)

	// 거리가 0에 가까우면 점 하나로 끝내야 합니다.
	steps := h.path(Point{X: 100, Y: 100}, Point{X: 100.2, Y: 100.1})
	if len(steps) != 1 {
		t.Errorf("거의 같은 위치인데 점 %d개", len(steps))
	}
	if steps[0].Point != (Point{X: 100.2, Y: 100.1}) {
		t.Errorf("목표에 도달하지 않음: %+v", steps[0].Point)
	}
}

// TestMinJerkProfile은 최소 저크 곡선의 경계 조건을 확인합니다.
func TestMinJerkProfile(t *testing.T) {
	if got := minJerk(0); got != 0 {
		t.Errorf("minJerk(0) = %v, want 0", got)
	}
	if got := minJerk(1); math.Abs(got-1) > 1e-12 {
		t.Errorf("minJerk(1) = %v, want 1", got)
	}
	// 단조 증가해야 합니다.
	prev := -1.0
	for i := range 101 {
		v := minJerk(float64(i) / 100)
		if v < prev {
			t.Fatalf("t=%.2f에서 감소함: %v < %v", float64(i)/100, v, prev)
		}
		prev = v
	}
	// 중간이 가장 빠릅니다 — 0.5 부근의 기울기가 양 끝보다 커야 합니다.
	slopeMid := minJerk(0.55) - minJerk(0.45)
	slopeEnd := minJerk(0.1) - minJerk(0.0)
	if slopeMid <= slopeEnd {
		t.Errorf("중간 기울기 %.4f가 시작 기울기 %.4f보다 크지 않음", slopeMid, slopeEnd)
	}
}

func TestNoHumanizeLeavesSessionWithoutHumanizer(t *testing.T) {
	// 순수 구성 검사이므로 브라우저가 필요 없습니다.
	s := &Session{opts: Options{NoHumanize: true}}
	if s.human != nil {
		t.Error("NoHumanize인데 humanizer가 있음")
	}
}

// TestDriftHasMomentum은 배회가 관성을 갖는지 확인합니다.
//
// 매번 새 방향을 뽑으면 방향 전환 횟수가 폭증합니다. 실측에서 36회가
// 나왔고 사람은 10~24회였습니다. 관성이 있으면 연속한 변위의 방향이
// 대체로 이어져야 합니다.
func TestDriftHasMomentum(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 77)

	const n = 400
	var flips int
	px, py := h.driftStep()
	for range n {
		x, y := h.driftStep()
		// 내적이 음수면 방향이 90도 넘게 꺾인 것입니다.
		if px*x+py*y < 0 {
			flips++
		}
		px, py = x, y
	}

	// 무작위라면 절반쯤이 뒤집힙니다. 관성이 있으면 훨씬 적어야 합니다.
	if ratio := float64(flips) / n; ratio > 0.25 {
		t.Errorf("방향 반전 비율 %.2f — 관성이 동작하지 않는 것으로 보임", ratio)
	}
}

// TestDriftStaysBounded는 배회가 무한정 멀어지지 않는지 확인합니다.
// 관성이 1에 가까우면 한 방향으로 계속 흘러 화면 밖으로 나갑니다.
func TestDriftStaysBounded(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 13)

	x, y := 0.0, 0.0
	maxDist := 0.0
	for range 2000 {
		dx, dy := h.driftStep()
		x += dx
		y += dy
		maxDist = math.Max(maxDist, math.Hypot(x, y))
	}

	// 화면 크기를 훌쩍 넘어가면 안 됩니다.
	if maxDist > 5000 {
		t.Errorf("배회가 %.0fpx까지 벗어남 — 관성이 너무 강합니다", maxDist)
	}
}

func TestThinkIsNoopWithoutHumanizer(t *testing.T) {
	s := &Session{opts: Options{NoHumanize: true}}
	if err := s.Think(context.Background()); err != nil {
		t.Errorf("흉내가 꺼져 있는데 오류: %v", err)
	}
}

// --- Glance: 이미 정한 것을 실행하기까지의 간격 ---

// TestGlanceIsFasterAndTighterThanThink는 두 모드가 실제로 다른지 봅니다.
//
// 사람 세션 표본에서 두 모드가 뚜렷했습니다. 읽고 판단하는 구간은 평균
// 2982ms에 편차 1502ms로 넓게 퍼졌고, 이미 정한 것을 누르는 구간은 평균
// 704ms에 편차 128ms로 거의 일정했습니다.
//
// 편차 자체가 정보입니다. 둘이 같은 분포를 쓰면 나눈 의미가 없습니다.
func TestGlanceIsFasterAndTighterThanThink(t *testing.T) {
	p := DefaultProfile()

	if p.GlanceTime.Mean >= p.ThinkTime.Mean {
		t.Errorf("Glance가 Think보다 안 짧음: %v vs %v",
			p.GlanceTime.Mean, p.ThinkTime.Mean)
	}
	if p.GlanceTime.StdDev >= p.ThinkTime.StdDev {
		t.Errorf("Glance가 Think보다 안 좁음: 편차 %v vs %v — "+
			"결정이 끝난 구간은 일정해야 합니다",
			p.GlanceTime.StdDev, p.ThinkTime.StdDev)
	}
	if p.GlanceTime.Min <= 0 {
		t.Error("Glance 최솟값이 0 이하 — 즉시 반응하면 사람이 아닙니다")
	}
}

// TestGlanceDrawsFromItsOwnDistribution은 뽑은 값이 실제로 그 분포를
// 따르는지 봅니다. 상수를 돌려주면 그것대로 신호입니다.
func TestGlanceDrawsFromItsOwnDistribution(t *testing.T) {
	h := newHumanizer(DefaultProfile(), 42)

	const n = 400
	var sum float64
	seen := map[time.Duration]int{}
	var minSeen = time.Hour

	for range n {
		d := h.dur(h.profile.GlanceTime)
		sum += float64(d)
		seen[d]++
		if d < minSeen {
			minSeen = d
		}
	}

	mean := time.Duration(sum / n)
	want := time.Duration(DefaultProfile().GlanceTime.Mean) * time.Millisecond
	if mean < want*7/10 || mean > want*13/10 {
		t.Errorf("평균 %v, want %v 근처", mean, want)
	}
	if len(seen) < n/4 {
		t.Errorf("서로 다른 값이 %d개뿐 — 사실상 상수입니다", len(seen))
	}
	floor := time.Duration(DefaultProfile().GlanceTime.Min) * time.Millisecond
	if minSeen < floor {
		t.Errorf("최솟값 %v가 하한 %v보다 작음", minSeen, floor)
	}
}

// TestGlanceMethodUsesGlanceTime은 Glance()가 실제로 자기 분포를 쓰는지
// 봅니다.
//
// 분포를 직접 불러 보는 것만으로는 부족합니다. 메서드가 엉뚱하게
// ThinkTime을 집어도 그 검사는 통과합니다. 실제로 걸린 시간을 재야 합니다.
//
// # 시드를 고정하는 이유
//
// 처음에는 시드 없이 여섯 번씩 재서 평균을 비교했는데, CI에서 한 번
// 실패했습니다. ThinkTime은 편차가 900ms라 표본 여섯 개의 평균은
// 표준오차가 ±367ms입니다. Glance(704ms)와 겹칠 수밖에 없어서, 언젠가
// 반드시 실패하는 시험이었습니다.
//
// 표본을 늘리면 실제로 그만큼 자야 해서 시험이 몇 분씩 걸립니다.
// 시드를 고정하면 뽑히는 값이 매번 같아져서 몇 번만 재도 결정적입니다.
func TestGlanceMethodUsesGlanceTime(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	s, err := Open(ctx, Options{Headless: true, Timeout: 20 * time.Second, Seed: 20260815})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	measure := func(f func(context.Context) error, n int) time.Duration {
		t.Helper()
		start := time.Now()
		for range n {
			if err := f(ctx); err != nil {
				t.Fatalf("호출: %v", err)
			}
		}
		return time.Since(start) / time.Duration(n)
	}

	const n = 4
	glance := measure(s.Glance, n)
	think := measure(s.Think, n)
	t.Logf("Glance 평균 %v · Think 평균 %v (시드 고정, %d회씩)", glance, think, n)

	if glance >= think {
		t.Errorf("Glance가 Think보다 안 짧음: %v vs %v — "+
			"Glance가 ThinkTime을 쓰고 있을 수 있습니다", glance, think)
	}
}
