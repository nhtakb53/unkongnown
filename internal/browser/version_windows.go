package browser

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows에서는 실행 파일의 버전 리소스를 읽습니다.
//
// # 왜 --version이 안 되는가
//
// Chrome은 Windows에서 GUI 서브시스템 앱입니다. 부모 콘솔에 붙지 않으므로
// --version을 줘도 stdout에 아무것도 쓰지 않습니다. 실측한 결과입니다.
//
//	PS> & "C:\Program Files\Google\Chrome\Application\chrome.exe" --version
//	exit   :
//	stdout : []
//
// 그래서 Windows에서 DetectVersion은 늘 실패했습니다. 캡처에 browser
// 필드가 비고, 골든이 낡았는지는 UA의 major로만 판단하게 됩니다 —
// 어느 빌드에서 뜬 골든인지가 사라집니다.
//
// 파일이 스스로 들고 있는 버전 리소스를 읽으면 정확히 나옵니다. 탐색기가
// 속성 창에 보여주는 그 값입니다.
func versionFromBinary(exe string) (Version, error) {
	size, err := windows.GetFileVersionInfoSize(exe, nil)
	if err != nil {
		return Version{}, fmt.Errorf("browser: 버전 리소스 크기: %w", err)
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(exe, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return Version{}, fmt.Errorf("browser: 버전 리소스 읽기: %w", err)
	}

	v := Version{Full: fixedFileVersion(buf)}
	if v.Full == "" {
		return Version{}, fmt.Errorf("browser: 버전 리소스에 버전이 없음")
	}
	major, ok := leadingNumber(v.Full)
	if !ok {
		return Version{}, fmt.Errorf("browser: 버전 %q에서 major를 못 읽음", v.Full)
	}
	v.Major = major

	// 제품 이름은 있으면 좋고 없어도 됩니다. Chrome과 Chromium을
	// 가르는 데만 씁니다.
	v.Product = productName(buf)
	return v, nil
}

// fixedFileVersion은 VS_FIXEDFILEINFO에서 네 자리 버전을 만듭니다.
//
// 문자열 블록이 아니라 숫자 블록입니다. 언어·코드페이지를 타지 않아
// 인코딩 사고가 없습니다.
func fixedFileVersion(buf []byte) string {
	var p unsafe.Pointer
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&p), &n); err != nil {
		return ""
	}
	if n < uint32(unsafe.Sizeof(windows.VS_FIXEDFILEINFO{})) {
		return ""
	}
	fi := (*windows.VS_FIXEDFILEINFO)(p)
	return fmt.Sprintf("%d.%d.%d.%d",
		fi.ProductVersionMS>>16, fi.ProductVersionMS&0xffff,
		fi.ProductVersionLS>>16, fi.ProductVersionLS&0xffff)
}

// productName은 문자열 블록에서 ProductName을 읽습니다.
//
// 문자열 블록은 언어·코드페이지별로 나뉘어 있어서, 먼저 번역 목록을
// 읽어 실제로 존재하는 블록 경로를 만들어야 합니다.
func productName(buf []byte) string {
	var p unsafe.Pointer
	var n uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\VarFileInfo\Translation`,
		unsafe.Pointer(&p), &n); err != nil || n < 4 {
		return ""
	}
	// 앞의 4바이트가 첫 번역입니다 — 16비트 언어, 16비트 코드페이지.
	lang := *(*uint16)(p)
	page := *(*uint16)(unsafe.Add(p, 2))

	var sp unsafe.Pointer
	var sn uint32
	sub := fmt.Sprintf(`\StringFileInfo\%04x%04x\ProductName`, lang, page)
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), sub, unsafe.Pointer(&sp), &sn); err != nil {
		return ""
	}
	if sn == 0 {
		return ""
	}
	return windows.UTF16PtrToString((*uint16)(sp))
}
