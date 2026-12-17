.PHONY: help build test race vet lint probe golden baseline self check selfcheck \
	behavior-golden behavior-self enginea enginea-check session-golden session-self session-check ci clean

GOLDEN     ?= testdata/golden/chrome-154-$(shell go env GOOS).json
BASELINE   ?= testdata/golden/go-stdlib.json
SELFCAP    ?= testdata/golden/engine.json
ENGINEA    ?= testdata/golden/enginea.json
BEHAVE_DIR  ?= testdata/golden/behavior
SESSION_DIR ?= testdata/golden/session
N          ?= 01
LABEL      ?= Chrome 수동 (골든)
LANG_TAGS  ?= ko,en-US,en
BIN        := bin/unkongnown
REPORT     ?= report.xml
ARTIFACTS  ?= testdata/artifacts

help:
	@echo "unkongnown — 브라우저 지문 계측 하네스"
	@echo
	@echo "  make test       테스트 실행 (경합 검출 포함)"
	@echo "  make build      바이너리 빌드 → $(BIN)"
	@echo "  make probe      계측 서버를 띄우고 접속마다 지문 표시"
	@echo
	@echo "  make golden     진짜 Chrome을 열어 기준선을 다시 캡처 (수동, 클릭 필요)"
	@echo "  make baseline   Go 표준 클라이언트 기준선을 캡처 (자동)"
	@echo "  make self       unkongnown 엔진으로 자기 자신을 캡처 (자동)"
	@echo
	@echo "  make check      baseline을 새로 뜬 뒤 golden과 비교"
	@echo "  make selfcheck  엔진으로 자기 자신을 뜬 뒤 golden과 비교"
	@echo "  make enginea-check  Engine A(브라우저 없음)를 golden과 비교"
	@echo
	@echo "  make behavior-golden N=01   사람 조작 표본 수집 (수동, 여러 번 반복)"
	@echo "  make behavior-self          엔진 조작 표본 수집 (자동)"
	@echo
	@echo "  make session-golden N=01    사람이 흐름을 밟은 세션 수집 (수동)"
	@echo "  make session-self           엔진이 흐름을 밟은 세션 수집 (자동)"
	@echo "  make session-check          엔진 세션 5개를 사람 표본 범위와 대조"
	@echo
	@echo "  make ci         테스트를 돌리고 JUnit 리포트를 남깁니다 → $(REPORT)"
	@echo
	@echo "  변수: GOLDEN=$(GOLDEN)"
	@echo "        BASELINE=$(BASELINE)"

build:
	go build -o $(BIN) ./cmd/unkongnown

test: race

race:
	go test ./... -race -timeout 1200s

vet:
	go vet ./...

lint: vet
	gofmt -l . | tee /dev/stderr | (! read)

probe:
	go run ./cmd/unkongnown probe

# golden은 사람이 직접 브라우저에서 인증서 경고를 통과해야 하므로 수동입니다.
# 이것이 모든 비교의 기준선이 되므로, 자동화된 브라우저로 뜨면 안 됩니다.
golden:
	go run ./cmd/unkongnown capture -open -label "$(LABEL)" -o $(GOLDEN) -timeout 120s

# baseline은 브라우저 없이 Go 표준 클라이언트로 뜨므로 완전 자동입니다.
baseline:
	go run ./cmd/unkongnown capture -self -o $(BASELINE) -timeout 30s

# self는 우리 엔진으로 계측 페이지를 엽니다. 도구가 자기 자신을 채점하는 경로입니다.
self:
	go run ./cmd/unkongnown capture -engine -lang "$(LANG_TAGS)" -o $(SELFCAP) -timeout 60s

selfcheck: self
	@echo
	@go run ./cmd/unkongnown diff $(GOLDEN) $(SELFCAP) || true

# 행동 계측은 조작이 있어야 값이 생깁니다. 사람 표본은 여러 번 떠야
# 분포(범위·편차)가 잡히므로 N을 바꿔가며 반복합니다.
behavior-golden:
	go run ./cmd/unkongnown capture -open -behavior \
		-label "사람 조작 $(N)" -o $(BEHAVE_DIR)/human-$(N).json -timeout 120s

# 엔진 출력도 난수라 여러 번 떠야 판정이 안정됩니다.
behavior-self:
	@for i in 1 2 3 4 5; do \
		go run ./cmd/unkongnown capture -engine -behavior \
			-label "엔진 조작 $$i" -o $(BEHAVE_DIR)/engine/run-$$i.json -timeout 60s \
			2>/dev/null | tail -1; \
	done

# Engine A는 브라우저 없이 uTLS로 붙습니다. JS가 없으므로 0·1층만 찹니다.
enginea:
	go run ./cmd/unkongnown capture -engine-a -o $(ENGINEA) -timeout 30s

enginea-check: enginea
	@echo
	@go run ./cmd/unkongnown diff $(GOLDEN) $(ENGINEA) || true

check: baseline
	@echo
	@go run ./cmd/unkongnown diff $(GOLDEN) $(BASELINE) || true

# 세션 축은 요청 하나가 아니라 요청들 사이의 관계를 봅니다.
# 사람 표본은 브라우저에서 직접 흐름을 밟아야 하므로 수동입니다.
session-golden:
	go run ./cmd/unkongnown session -open \
		-label "사람 세션 $(N)" -o $(SESSION_DIR)/human-$(N).json -timeout 180s

# 엔진 출력도 난수라 여러 번 떠야 판정이 안정됩니다.
session-self:
	@for i in 1 2 3 4 5; do \
		go run ./cmd/unkongnown session -engine -think -label "엔진 $$i" \
			-o $(SESSION_DIR)/engine/run-$$i.json -timeout 120s 2>&1 | tail -1; \
	done

session-check: session-self
	@echo
	@go run ./cmd/unkongnown session -judge $(SESSION_DIR) $(SESSION_DIR)/engine || true

# ci는 테스트 결과를 CI가 읽을 수 있는 형태로 남깁니다.
#
# go test의 종료 코드를 살려 두는 것이 핵심입니다. 파이프로 바로 넘기면
# 파이프 끝의 종료 코드만 남아 실패가 초록불이 됩니다. 그래서 결과를
# 파일에 받아 두고, 변환한 뒤, 원래 코드로 끝냅니다.
ci: build
	@rm -rf $(ARTIFACTS)
	@set -o pipefail 2>/dev/null || true; \
	go test -json ./... -timeout 1200s -count=1 > .test.json; \
	code=$$?; \
	$(BIN) junit -i .test.json -o $(REPORT) -artifacts $(ARTIFACTS) -name unkongnown; \
	rm -f .test.json; \
	exit $$code

clean:
	rm -rf bin $(REPORT) .test.json
