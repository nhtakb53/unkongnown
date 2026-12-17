package engine

// 이 파일의 JS는 격리 세계에서 실행됩니다. 격리 세계는 페이지와 DOM은
// 공유하지만 JS 전역은 공유하지 않으므로, 여기서 무엇을 하든 페이지의
// 스크립트에게는 보이지 않습니다(2층 방어).
//
// 모든 조각은 상태 없는 함수 표현식입니다. 페이지에 헬퍼를 미리 심어두지
// 않는 이유는, 심어둔 것 자체가 흔적이 될 여지를 아예 없애기 위해서입니다.

// jsActionability는 요소가 실제로 조작 가능한 상태인지 판정합니다.
//
// 단순히 "존재하는가"만 보면 테스트가 불안정해집니다. 애니메이션 중이거나,
// 모달에 가려져 있거나, 화면 밖에 있는 요소를 클릭하면 엉뚱한 곳이 눌립니다.
// 그래서 다섯 가지를 봅니다.
//
//  1. 존재      querySelector가 찾는가
//  2. 표시      display/visibility와 크기가 유효한가
//  3. 활성      disabled/aria-disabled가 아닌가
//  4. 안정      두 프레임에 걸쳐 위치가 그대로인가 (애니메이션 배제)
//  5. 도달      그 좌표의 최상위 요소가 대상이거나 그 자손인가 (가림 배제)
//
// 반환값의 state가 "ready"면 x,y가 클릭할 좌표입니다.
const jsActionability = `async (selector) => {
  const el = document.querySelector(selector);
  if (!el) return { state: "missing" };

  el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });

  const style = getComputedStyle(el);
  if (style.visibility === "hidden" || style.display === "none") {
    return { state: "hidden" };
  }
  if (el.disabled === true || el.getAttribute("aria-disabled") === "true") {
    return { state: "disabled" };
  }

  const r1 = el.getBoundingClientRect();
  if (r1.width <= 0 || r1.height <= 0) return { state: "zero-size" };

  // 두 프레임을 기다린 뒤 위치가 그대로인지 봅니다.
  // 한 프레임만 보면 이제 막 시작한 애니메이션을 놓칩니다.
  await new Promise((res) => requestAnimationFrame(() => requestAnimationFrame(res)));

  const r2 = el.getBoundingClientRect();
  const moved =
    Math.abs(r1.x - r2.x) > 0.5 || Math.abs(r1.y - r2.y) > 0.5 ||
    Math.abs(r1.width - r2.width) > 0.5 || Math.abs(r1.height - r2.height) > 0.5;
  if (moved) return { state: "moving" };

  const x = r2.left + r2.width / 2;
  const y = r2.top + r2.height / 2;
  if (x < 0 || y < 0 || x > innerWidth || y > innerHeight) {
    return { state: "offscreen" };
  }

  // 그 좌표를 실제로 누르면 무엇이 눌리는지 확인합니다.
  const top = document.elementFromPoint(x, y);
  if (!top) return { state: "covered" };
  if (top !== el && !el.contains(top)) {
    return { state: "covered", by: top.tagName.toLowerCase() };
  }

  return { state: "ready", x, y, w: r2.width, h: r2.height };
}`

// jsExists는 요소의 존재 여부만 봅니다. 값 읽기처럼 좌표가 필요 없는
// 동작에서 씁니다.
const jsExists = `(selector) => document.querySelector(selector) !== null`

// jsText는 요소의 보이는 텍스트를 돌려줍니다.
// textContent가 아니라 innerText인 이유는 숨겨진 텍스트를 빼기 위해서입니다.
const jsText = `(selector) => {
  const el = document.querySelector(selector);
  return el === null ? null : el.innerText;
}`

// jsAttribute는 속성 값을 돌려줍니다. 없으면 null입니다.
const jsAttribute = `(selector, name) => {
  const el = document.querySelector(selector);
  return el === null ? null : el.getAttribute(name);
}`

// jsValue는 입력 요소의 현재 값을 돌려줍니다.
const jsValue = `(selector) => {
  const el = document.querySelector(selector);
  return el === null ? null : (el.value ?? null);
}`

// jsSelectAll은 입력 요소에 포커스를 주고 기존 내용을 선택합니다.
//
// 선택 상태에서 타이핑하면 내용이 대체됩니다. JS로 value를 직접 덮어쓰지
// 않는 이유는, 그렇게 하면 실제 키 이벤트가 발생하지 않아 프레임워크의
// 입력 핸들러가 반응하지 않기 때문입니다.
const jsSelectAll = `(selector) => {
  const el = document.querySelector(selector);
  if (el === null) return false;
  el.focus();
  if (typeof el.select === "function") { el.select(); return true; }
  const range = document.createRange();
  range.selectNodeContents(el);
  const sel = getSelection();
  sel.removeAllRanges();
  sel.addRange(range);
  return true;
}`

// jsSelectOption은 <select>의 옵션을 고릅니다.
//
// 실제 마우스로 고르지 않는 이유는 네이티브 드롭다운이 OS가 그리는
// 창이라 CDP 입력 이벤트가 닿지 않기 때문입니다. Playwright도 같은
// 이유로 JS를 씁니다.
//
// 그래서 여기서 발생하는 change 이벤트는 isTrusted가 false입니다.
// 클릭·타이핑과 달리 이 부분은 합성 이벤트로 남습니다.
const jsSelectOption = `(selector, values) => {
  const el = document.querySelector(selector);
  if (el === null) return { ok: false, reason: "missing" };
  if (el.tagName !== "SELECT") return { ok: false, reason: "not-select" };

  const wanted = new Set(values);
  let matched = 0;
  for (const opt of el.options) {
    const hit = wanted.has(opt.value) || wanted.has(opt.label);
    opt.selected = hit;
    if (hit) matched++;
  }
  if (matched === 0) {
    return {
      ok: false, reason: "no-match",
      available: Array.from(el.options, (o) => o.value),
    };
  }

  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
  return { ok: true, selected: Array.from(el.selectedOptions, (o) => o.value) };
}`

// jsChecked는 체크박스·라디오의 상태를 돌려줍니다.
// 요소가 없거나 해당 없으면 null입니다.
const jsChecked = `(selector) => {
  const el = document.querySelector(selector);
  if (el === null || typeof el.checked !== "boolean") return null;
  return el.checked;
}`

// jsCount는 셀렉터에 맞는 요소 수를 셉니다.
const jsCount = `(selector) => document.querySelectorAll(selector).length`

// jsVisible은 요소가 눈에 보이는지 봅니다.
// 조작 가능성(가림·안정성)까지 보지 않는 가벼운 검사입니다.
const jsVisible = `(selector) => {
  const el = document.querySelector(selector);
  if (el === null) return false;
  const st = getComputedStyle(el);
  if (st.visibility === "hidden" || st.display === "none") return false;
  const r = el.getBoundingClientRect();
  return r.width > 0 && r.height > 0;
}`

// jsEnabled는 요소가 조작 가능한 상태인지 봅니다.
const jsEnabled = `(selector) => {
  const el = document.querySelector(selector);
  if (el === null) return false;
  return el.disabled !== true && el.getAttribute("aria-disabled") !== "true";
}`

// jsTextAll은 셀렉터에 맞는 모든 요소의 텍스트를 돌려줍니다.
const jsTextAll = `(selector) =>
  Array.from(document.querySelectorAll(selector), (el) => el.innerText)`
