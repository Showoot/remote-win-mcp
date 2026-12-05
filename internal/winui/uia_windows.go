//go:build windows

package winui

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Interface identifiers, taken from the MIDL_INTERFACE annotations in the SDK's
// UIAutomationClient.h. Regenerate with scripts/uia_vtable.py rather than typing
// new ones from memory.
// guid keeps the literals below in the dotted order the header prints them in,
// and spares `go vet` the unkeyed-field complaint on every one of them.
func guid(d1 uint32, d2, d3 uint16, b0, b1, b2, b3, b4, b5, b6, b7 byte) windows.GUID {
	return windows.GUID{Data1: d1, Data2: d2, Data3: d3, Data4: [8]byte{b0, b1, b2, b3, b4, b5, b6, b7}}
}

var (
	clsidCUIAutomation = guid(0xff48dba4, 0x60ef, 0x4201, 0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e)

	iidAutomation     = guid(0x30cbe57d, 0xd9d0, 0x452a, 0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee)
	iidElement        = guid(0xd22108aa, 0x8ac5, 0x49a5, 0x83, 0x7b, 0x37, 0xbb, 0xb3, 0xd7, 0x59, 0x1e)
	iidElementArray   = guid(0x14314595, 0xb4bc, 0x4055, 0x95, 0xf2, 0x58, 0xf2, 0xe4, 0x2c, 0x98, 0x55)
	iidCacheRequest   = guid(0xb32a92b5, 0xbc25, 0x4078, 0x9c, 0x08, 0xd7, 0xee, 0x95, 0xc4, 0x8e, 0x03)
	iidTreeWalker     = guid(0x4042c624, 0x389c, 0x4afc, 0xa6, 0x30, 0x9d, 0xf8, 0x54, 0xa5, 0x41, 0xfc)
	iidInvokePattern  = guid(0xfb377fbe, 0x8ea6, 0x46d5, 0x9c, 0x73, 0x64, 0x99, 0x64, 0x2d, 0x30, 0x59)
	iidValuePattern   = guid(0xa94cd8b1, 0x0844, 0x4cd6, 0x9d, 0x2d, 0x64, 0x05, 0x37, 0xab, 0x39, 0xe9)
	iidTogglePattern  = guid(0x94cf8058, 0x9b8d, 0x4ab9, 0x8b, 0xfd, 0x4c, 0xd0, 0xa3, 0x3c, 0x8c, 0x70)
	iidExpandPattern  = guid(0x619be086, 0x1f4e, 0x4ee4, 0xba, 0xfa, 0x21, 0x01, 0x28, 0x73, 0x87, 0x30)
	iidSelItemPattern = guid(0xa8efa66a, 0x0fda, 0x421a, 0x91, 0x94, 0x38, 0x02, 0x1f, 0x35, 0x78, 0xea)
	iidScrollItemPatt = guid(0xb488300f, 0xd015, 0x4f19, 0x9c, 0x29, 0xbb, 0x59, 0x5e, 0x36, 0x45, 0xef)
)

// IUIAutomation slots.
const (
	sAutoGetRootElement      = 5
	sAutoElementFromHandle   = 6
	sAutoElementFromPoint    = 7
	sAutoGetFocusedElement   = 8
	sAutoCreateTreeWalker    = 13
	sAutoControlViewWalker   = 14
	sAutoContentViewWalker   = 15
	sAutoRawViewWalker       = 16
	sAutoCreateCacheRequest  = 20
	sAutoCompareElementsSlot = 3
)

// IUIAutomationElement slots. Absolute numbers include IUnknown's three.
const (
	sElemSetFocus                 = 3
	sElemFindAll                  = 6
	sElemFindAllBuildCache        = 8
	sElemBuildUpdatedCache        = 9
	sElemGetCurrentPattern        = 16
	sElemGetCachedPattern         = 17
	sElemCachedProcessId          = 52
	sElemCachedControlType        = 53
	sElemCachedLocalizedCtrlType  = 54
	sElemCachedName               = 55
	sElemCachedHasKeyboardFocus   = 58
	sElemCachedIsKeyboardFocus    = 59
	sElemCachedIsEnabled          = 60
	sElemCachedAutomationId       = 61
	sElemCachedClassName          = 62
	sElemCachedHelpText           = 63
	sElemCachedIsPassword         = 67
	sElemCachedNativeWindowHandle = 68
	sElemCachedIsOffscreen        = 70
	sElemCachedFrameworkId        = 72
	sElemCachedItemStatus         = 74
	sElemCachedBoundingRect       = 75
	sElemGetClickablePoint        = 84
	sElemCurrentName              = 23
	sElemCurrentControlType       = 21
	sElemCurrentBoundingRect      = 43
	sElemCurrentIsEnabled         = 28
	sElemCurrentIsOffscreen       = 38
	sElemCurrentNativeWindow      = 36
	sElemCurrentHasKeyboardFocus  = 26
	sElemCurrentIsKeyboardFocus   = 27
	sElemCurrentIsPassword        = 35
	sElemCurrentFrameworkId       = 40
	sElemCurrentItemStatus        = 42
	sElemCurrentHelpText          = 31
	sElemCurrentClassName         = 30
	sElemCurrentAutomationId      = 29
	sElemCurrentLocalizedCtrlType = 22
	sElemCurrentProcessId         = 20
)

// IUIAutomationTreeWalker slots.
const (
	sWalkGetParent             = 3
	sWalkGetFirstChild         = 4
	sWalkGetNextSibling        = 6
	sWalkFirstChildBuildCache  = 10
	sWalkNextSiblingBuildCache = 12
)

// IUIAutomationElementArray / IUIAutomationCacheRequest slots.
const (
	sArrayLength     = 3
	sArrayGetItem    = 4
	sCacheAddProp    = 3
	sCacheAddPattern = 4
	sCachePutMode    = 11
)

// Pattern slots (all pattern interfaces start their own methods at 3).
const (
	sPatternFirst = 3
)

// UIA_PropertyIds, UIA_PatternIds and UIA_ControlTypeIds from the same header.
const (
	propBoundingRectangle = 30001
	propControlType       = 30003
	propName              = 30005
	propHasKeyboardFocus  = 30008
	propIsKeyboardFocus   = 30009
	propIsEnabled         = 30010
	propAutomationId      = 30011
	propClassName         = 30012
	propHelpText          = 30013
	propIsPassword        = 30019
	propNativeWindow      = 30020
	propIsOffscreen       = 30022
	propFrameworkId       = 30024
	propItemStatus        = 30026

	patInvoke            = 10000
	patValue             = 10002
	patRangeValue        = 10003
	patExpandCollapse    = 10005
	patSelection         = 10001
	patSelectionItem     = 10010
	patToggle            = 10015
	patScrollItem        = 10017
	patLegacyIAccessible = 10018
)

const (
	elemModeFull = 1
)

// automation is the IUIAutomation factory everything else comes from.
type automation struct{ obj }

func newAutomation() (automation, error) {
	o, err := createInstance(&clsidCUIAutomation, &iidAutomation)
	if err != nil {
		return automation{}, err
	}
	// CoCreateInstance already handed back IUIAutomation, but asking for it once
	// through QueryInterface proves the IID lines up with what we call.
	if _, err := queryInterface(o, &iidAutomation, "QueryInterface(IUIAutomation)"); err != nil {
		o.release()
		return automation{}, err
	}
	return automation{o}, nil
}

func (a automation) elementFromWindow(hwnd uintptr) (obj, error) {
	var p uintptr
	if err := call(a.obj, sAutoElementFromHandle, uintptr(hwnd), uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("ElementFromHandle", err)
	}
	if p == 0 {
		return 0, &comError{Op: "ElementFromHandle", Text: "该句柄没有对应的 UIA 元素"}
	}
	return obj(p), nil
}

func (a automation) desktopRoot() (obj, error) {
	var p uintptr
	if err := call(a.obj, sAutoGetRootElement, uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("GetRootElement", err)
	}
	return obj(p), nil
}

func (a automation) elementAt(x, y int32) (obj, error) {
	var p uintptr
	if err := call(a.obj, sAutoElementFromPoint, uintptr(uint32(x)), uintptr(uint32(y)), uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("ElementFromPoint", err)
	}
	return obj(p), nil
}

func (a automation) controlViewWalker() (obj, error) {
	var p uintptr
	if err := call(a.obj, sAutoControlViewWalker, uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("get_ControlViewWalker", err)
	}
	return obj(p), nil
}

func (a automation) newCacheRequest() (obj, error) {
	var p uintptr
	if err := call(a.obj, sAutoCreateCacheRequest, uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("CreateCacheRequest", err)
	}
	return obj(p), nil
}

func (a automation) sameElement(x, y obj) (bool, error) {
	var same int32
	if err := call(a.obj, sAutoCompareElementsSlot, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&same))); err != nil {
		return false, wrapOp("CompareElements", err)
	}
	return same != 0, nil
}

// newCache builds the one cache request used for every walk: the properties the
// node rows carry plus the patterns whose support we report.
func (a automation) newCache(patterns ...int32) (obj, error) {
	req, err := a.newCacheRequest()
	if err != nil {
		return 0, err
	}
	props := []int32{
		propControlType, propName, propBoundingRectangle, propIsEnabled, propIsOffscreen,
		propAutomationId, propClassName, propIsKeyboardFocus, propHasKeyboardFocus,
		propIsPassword, propNativeWindow, propFrameworkId, propItemStatus, propHelpText,
	}
	for _, p := range props {
		if err := req.addProperty(p); err != nil {
			req.release()
			return 0, err
		}
	}
	for _, p := range patterns {
		if err := req.addPattern(p); err != nil {
			req.release()
			return 0, err
		}
	}
	// The scope stays at the cache request's default (TreeScope_Element): the walker's
	// *BuildCache methods supply the tree part themselves. Putting Children here makes
	// BuildUpdatedCache hand back an element the walker then refuses — measured, not
	// guessed, so do not "optimise" this back in.
	if err := req.putMode(elemModeFull); err != nil {
		req.release()
		return 0, err
	}
	return req, nil
}

func (r obj) addProperty(id int32) error {
	return wrapOp("CacheRequest.AddProperty", call(r, sCacheAddProp, uintptr(uint32(id))))
}

func (r obj) addPattern(id int32) error {
	return wrapOp("CacheRequest.AddPattern", call(r, sCacheAddPattern, uintptr(uint32(id))))
}

func (r obj) putMode(mode int32) error {
	return wrapOp("CacheRequest.put_AutomationElementMode", call(r, sCachePutMode, uintptr(uint32(mode))))
}

// walk helpers. A nil-error result with a 0 handle means "no such sibling",
// which is how the walker reports the end of a list.
func firstChild(walker, element, cache obj) (obj, error) {
	var p uintptr
	if err := call(walker, sWalkFirstChildBuildCache, uintptr(element), uintptr(cache), uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("GetFirstChildElementBuildCache", err)
	}
	return obj(p), nil
}

func nextSibling(walker, element, cache obj) (obj, error) {
	var p uintptr
	if err := call(walker, sWalkNextSiblingBuildCache, uintptr(element), uintptr(cache), uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("GetNextSiblingElementBuildCache", err)
	}
	return obj(p), nil
}

func (e obj) updatedCache(cache obj) (obj, error) {
	var p uintptr
	if err := call(e, sElemBuildUpdatedCache, uintptr(cache), uintptr(unsafe.Pointer(&p))); err != nil {
		return 0, wrapOp("BuildUpdatedCache", err)
	}
	return obj(p), nil
}

func (e obj) currentPattern(patternID int32) (obj, error) {
	var p uintptr
	if err := call(e, sElemGetCurrentPattern, uintptr(uint32(patternID)), uintptr(unsafe.Pointer(&p))); err != nil {
		if ce, ok := err.(*comError); ok && (ce.Code == eNoInterface || ce.Code == eNotSupported || ce.Code == eNotImpl) {
			return 0, nil // unsupported pattern is a normal answer, not a failure
		}
		return 0, wrapOp("GetCurrentPattern", err)
	}
	return obj(p), nil
}

// pattern resolves one control pattern on an element. GetCurrentPattern hands
// back an IUnknown, so the pattern IID has to be queried before any of its own
// slots are callable. A zero handle with nil error means the element does not
// support the pattern.
func (e obj) pattern(patternID int32, iid *windows.GUID, name string) (obj, error) {
	raw, err := e.currentPattern(patternID)
	if err != nil || raw == 0 {
		return 0, err
	}
	defer raw.release()
	out, err := queryInterface(raw, iid, "QueryInterface("+name+")")
	if err != nil {
		ce, ok := err.(*comError)
		if ok && (ce.Code == eNoInterface || ce.Code == eNotSupported) {
			return 0, nil
		}
		return 0, err
	}
	return out, nil
}

func (e obj) setFocus() error { return wrapOp("SetFocus", call(e, sElemSetFocus)) }

func (e obj) clickablePoint() (point, bool, error) {
	var pt point
	var got int32
	if err := call(e, sElemGetClickablePoint, uintptr(unsafe.Pointer(&pt)), uintptr(unsafe.Pointer(&got))); err != nil {
		return pt, false, wrapOp("GetClickablePoint", err)
	}
	return pt, got != 0, nil
}

// Typed property reads. Cached variants are plain memory lookups once the walk
// has filled the cache, which is why the snapshot costs ~2 COM calls per node.
func (e obj) stringProp(slot int) (string, error) {
	var p uintptr
	if err := call(e, slot, uintptr(unsafe.Pointer(&p))); err != nil {
		return "", err
	}
	return takeBstr(p), nil
}

func (e obj) intProp(slot int) (int32, error) {
	var v int32
	if err := call(e, slot, uintptr(unsafe.Pointer(&v))); err != nil {
		return 0, err
	}
	return v, nil
}

func (e obj) boolProp(slot int) (bool, error) {
	var v int32
	if err := call(e, slot, uintptr(unsafe.Pointer(&v))); err != nil {
		return false, err
	}
	return v != 0, nil
}

func (e obj) rectProp(slot int) (rect, error) {
	var r rect
	if err := call(e, slot, uintptr(unsafe.Pointer(&r))); err != nil {
		return r, err
	}
	return r, nil
}

func (e obj) hwndProp(slot int) (uintptr, error) {
	// UIA_HWND is `typedef void *UIA_HWND`: a pointer-sized out param. Writing it
	// into 4 bytes would let COM walk off the end of the stack variable.
	var v uintptr
	if err := call(e, slot, uintptr(unsafe.Pointer(&v))); err != nil {
		return 0, err
	}
	return v, nil
}

// Pattern calls.
func invoke(pat obj) error { return wrapOp("InvokePattern.Invoke", call(pat, sPatternFirst)) }
func toggle(pat obj) error { return wrapOp("TogglePattern.Toggle", call(pat, sPatternFirst)) }

func toggleState(pat obj) (int32, error) {
	return pat.intProp(sPatternFirst + 1)
}

func expand(pat obj, open bool) error {
	slot := sPatternFirst // Expand
	if !open {
		slot = sPatternFirst + 1 // Collapse
	}
	return wrapOp("ExpandCollapsePattern", call(pat, slot))
}

func expandState(pat obj) (int32, error) { return pat.intProp(sPatternFirst + 2) }

func selectItem(pat obj) error {
	return wrapOp("SelectionItemPattern.Select", call(pat, sPatternFirst))
}

func itemSelected(pat obj) (bool, error) { return pat.boolProp(sPatternFirst + 3) }

func scrollIntoView(pat obj) error {
	return wrapOp("ScrollItemPattern.ScrollIntoView", call(pat, sPatternFirst))
}

func valueText(pat obj) (string, error) {
	s, err := pat.stringProp(sPatternFirst + 1)
	return s, wrapOp("ValuePattern.get_CurrentValue", err)
}

func valueIsReadonly(pat obj) (bool, error) {
	v, err := pat.boolProp(sPatternFirst + 2)
	return v, wrapOp("ValuePattern.get_CurrentIsReadOnly", err)
}

func setValueText(pat obj, text string) error {
	bstr, err := allocBstr(text)
	if err != nil {
		return err
	}
	defer procSysFreeString.Call(bstr)
	return wrapOp("ValuePattern.SetValue", call(pat, sPatternFirst, bstr))
}
