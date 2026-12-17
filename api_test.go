// Package unkongnown의 공개 표면을 지킵니다.
//
// 이 파일은 기능을 시험하지 않습니다. "밖에서 쓸 수 있는가"라는 성질을
// 지킵니다.
//
// # 왜 필요한가
//
// 한동안 이 저장소는 전부 internal/ 아래 있었습니다. 빌드도 되고 테스트도
// 통과했지만, 밖에서는 브라우저 하나 띄울 수 없었습니다. 라이브러리라고
// 부르면서 정작 남이 못 쓰는 상태였는데 아무 검사도 그것을 알려주지
// 않았습니다.
//
// 공개 타입이 내부 타입을 새는 것도 같은 문제입니다. 빌드는 통과하지만
// 밖에서 그 타입의 이름을 적을 수 없어서, 변수에 담거나 함수로 넘길 수
// 없습니다. 반쪽짜리 API가 됩니다.
package unkongnown

import (
	"go/importer"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

// publicPackages는 밖에서 쓸 수 있어야 하는 패키지입니다.
var publicPackages = []string{
	"github.com/nhtakb53/unkongnown/engine",
	"github.com/nhtakb53/unkongnown/enginea",
	"github.com/nhtakb53/unkongnown/cdp",
	"github.com/nhtakb53/unkongnown/unktest",
}

// TestPublicAPIDoesNotLeakInternalTypes는 공개 API가 내부 타입을
// 드러내지 않는지 봅니다.
//
// 새면 밖에서 그 타입의 이름을 적을 수 없습니다. 메서드는 부를 수 있어도
// 변수에 담거나 함수 인자로 넘기지 못해서, 실질적으로 반쪽입니다.
func TestPublicAPIDoesNotLeakInternalTypes(t *testing.T) {
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)

	for _, path := range publicPackages {
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatalf("%s 읽기: %v", path, err)
		}

		scope := pkg.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			if !obj.Exported() {
				continue
			}
			for _, leak := range internalTypesIn(obj.Type()) {
				t.Errorf("%s.%s가 내부 타입을 드러냅니다: %s\n"+
					"  밖에서는 이 타입의 이름을 적을 수 없어 변수에 담거나 넘길 수 없습니다.\n"+
					"  그 패키지를 공개하거나, 시그니처에서 빼야 합니다.",
					pkg.Name(), name, leak)
			}
		}
	}
}

// internalTypesIn은 타입에서 닿을 수 있는 내부 타입을 모읍니다.
//
// 메서드 시그니처와 구조체의 공개 필드까지 봅니다. 반환값 하나만 봐도
// 안 되고 필드만 봐도 안 됩니다 — 어느 쪽으로든 새면 같은 문제입니다.
func internalTypesIn(t types.Type) []string {
	var found []string
	seen := map[types.Type]bool{}

	var walk func(types.Type)
	walk = func(tp types.Type) {
		if tp == nil || seen[tp] {
			return
		}
		seen[tp] = true

		switch x := tp.(type) {
		case *types.Named:
			if p := x.Obj().Pkg(); p != nil && isInternal(p.Path()) {
				found = append(found, p.Path()+"."+x.Obj().Name())
				return // 내부 타입 안쪽까지 파고들 필요는 없습니다.
			}
			for i := range x.NumMethods() {
				m := x.Method(i)
				if m.Exported() {
					walk(m.Type())
				}
			}
			walk(x.Underlying())

		case *types.Signature:
			walkTuple(x.Params(), walk)
			walkTuple(x.Results(), walk)

		case *types.Struct:
			for i := range x.NumFields() {
				if f := x.Field(i); f.Exported() {
					walk(f.Type())
				}
			}

		case *types.Pointer:
			walk(x.Elem())
		case *types.Slice:
			walk(x.Elem())
		case *types.Array:
			walk(x.Elem())
		case *types.Map:
			walk(x.Key())
			walk(x.Elem())
		case *types.Chan:
			walk(x.Elem())

		case *types.Interface:
			for i := range x.NumMethods() {
				if m := x.Method(i); m.Exported() {
					walk(m.Type())
				}
			}
		}
	}
	walk(t)
	return found
}

func walkTuple(tup *types.Tuple, walk func(types.Type)) {
	if tup == nil {
		return
	}
	for i := range tup.Len() {
		walk(tup.At(i).Type())
	}
}

// isInternal은 이 모듈의 internal 패키지인지 봅니다.
//
// 남의 모듈의 internal은 애초에 우리 시그니처에 나올 수 없으므로
// 우리 것만 봅니다.
func isInternal(path string) bool {
	const mod = "github.com/nhtakb53/unkongnown/"
	return strings.HasPrefix(path, mod) &&
		strings.Contains(strings.TrimPrefix(path, mod), "internal/")
}

// TestEngineIsReachableFromOutside는 엔진을 여는 데 필요한 것이
// 전부 공개인지 봅니다.
//
// 이름만 확인합니다. 실제로 도는지는 각 패키지의 테스트가 봅니다.
func TestEngineIsReachableFromOutside(t *testing.T) {
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)

	pkg, err := imp.Import("github.com/nhtakb53/unkongnown/engine")
	if err != nil {
		t.Fatalf("engine 읽기: %v", err)
	}
	scope := pkg.Scope()

	// 서비스에서 브라우저를 몰려면 최소한 이것들이 있어야 합니다.
	for _, name := range []string{
		"Open",           // 세션 열기
		"Options",        // 설정
		"Session",        // 조종
		"FindBrowser",    // 브라우저가 있는지 확인
		"ErrNoBrowser",   // 없을 때 구분
		"BrowserVersion", // 어느 버전인지
		"ProfilePath",    // 지속 프로필
		"ForgetProfile",
	} {
		if obj := scope.Lookup(name); obj == nil || !obj.Exported() {
			t.Errorf("engine.%s가 공개돼 있지 않습니다 — 서비스에서 쓸 수 없습니다", name)
		}
	}
}

// TestNoPackageIsAccidentallyPublic은 계측 하네스가 실수로 공개되지
// 않았는지 봅니다.
//
// 공개 표면은 한 번 내주면 되돌리기 어렵습니다. 늘어나는 것을 눈치채지
// 못하면 안 됩니다.
func TestNoPackageIsAccidentallyPublic(t *testing.T) {
	// 계측 도구는 CLI가 쓰는 것이지 남이 쓸 것이 아닙니다.
	shouldStayInternal := []string{
		"probe", "ja4", "h2fp", "jsprobe", "golden",
		"behavior", "session", "clienthello", "tap", "selfsign", "junit",
		"browser",
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)

	for _, name := range shouldStayInternal {
		path := "github.com/nhtakb53/unkongnown/" + name
		if _, err := imp.Import(path); err == nil {
			t.Errorf("%s가 공개됐습니다 — 계측 도구는 안에 있어야 합니다", path)
		}
	}
}
