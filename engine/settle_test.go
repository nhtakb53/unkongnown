package engine

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 화면 기하가 실제로 바뀔 때까지 기다리는 부분.
//
// CDP 호출은 곧바로 돌아오지만 재배치는 그 뒤에 일어납니다. 그 틈에
// innerWidth를 읽으면 옛 값이 나오고, 느린 기계일수록 틈이 큽니다 —
// 리눅스 러너에서 ClearViewport 뒤에 덮어쓴 값이 그대로 나왔습니다.
//
// 브라우저 없이 잽니다. 재배치 지연을 브라우저로 재현하려면 기계 속도에
// 기대야 하는데, 그러면 시험이 다시 갈립니다.

func TestSettleViewportReturnsAsSoonAsItMatches(t *testing.T) {
	reads := 0
	read := func(context.Context) (int, int, error) {
		reads++
		if reads < 3 {
			return 333, 555, nil // 아직 옛 값
		}
		return 780, 600, nil
	}

	if !settleViewport(context.Background(), time.Millisecond, read,
		func(w, h int) bool { return w == 780 }) {
		t.Fatal("바뀌었는데 못 봤습니다")
	}
	if reads != 3 {
		t.Errorf("%d번 읽었습니다 — 맞자마자 끝나야 합니다", reads)
	}
}

func TestSettleViewportGivesUpWhenItNeverChanges(t *testing.T) {
	// 실제 창 크기가 덮어쓴 값과 같으면 영영 안 바뀝니다. 그때 영원히
	// 기다리면 ClearViewport가 멈춥니다.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	settled := settleViewport(ctx, time.Millisecond,
		func(context.Context) (int, int, error) { return 333, 555, nil },
		func(w, h int) bool { return w != 333 })

	if settled {
		t.Error("안 바뀌었는데 바뀌었다고 합니다")
	}
}

func TestSettleViewportKeepsTryingAfterReadErrors(t *testing.T) {
	// 재배치 중에는 잠깐 못 읽을 수 있습니다. 한 번 실패했다고 포기하면
	// 기다리는 의미가 없습니다.
	reads := 0
	read := func(context.Context) (int, int, error) {
		reads++
		if reads < 4 {
			return 0, 0, errors.New("아직 못 읽음")
		}
		return 780, 600, nil
	}

	if !settleViewport(context.Background(), time.Millisecond, read,
		func(w, h int) bool { return w == 780 }) {
		t.Fatal("읽기 실패 뒤에 포기했습니다")
	}
}

func TestSettleViewportIgnoresValuesFromFailedReads(t *testing.T) {
	// 읽기가 실패했으면 함께 온 값은 쓰레기입니다. 그것으로 판정하면
	// 안 바뀐 것을 바뀌었다고 하게 됩니다.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	settled := settleViewport(ctx, time.Millisecond,
		func(context.Context) (int, int, error) { return 780, 600, errors.New("실패") },
		func(w, h int) bool { return w == 780 })

	if settled {
		t.Error("실패한 읽기의 값을 믿었습니다")
	}
}
