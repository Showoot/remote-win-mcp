"""Dump UIA COM vtable slots from the Windows SDK's UIAutomationClient.h.

The Go bindings in internal/winui call these interfaces through raw vtable
offsets, so every slot index has to match Microsoft's declared order exactly.
This script is the source of truth for those numbers: point it at a copy of the
SDK header (or any faithful MIDL-generated mirror) and it prints the indices.

Usage:
    python scripts/uia_vtable.py path/to/UIAutomationClient.h slots IUIAutomation IUIAutomationInvokePattern
    python scripts/uia_vtable.py path/to/UIAutomationClient.h iid IUIAutomationElement
    python scripts/uia_vtable.py path/to/UIAutomationClient.h consts "UIA_.*ControlTypeId"

`slots` prints absolute vtable indices (0-2 are IUnknown's), `iid` prints Go
windows.GUID literals, `consts` prints UIA_*Id values as Go const lines.
"""

import re
import sys

MIDL = re.compile(r'MIDL_INTERFACE\("([0-9a-fA-F-]{36})"\)')
IFACE = re.compile(r"^\s*(I\w+)\s*:\s*public\s+(\w+)\s*$")
METHOD = re.compile(r"virtual\s+[\w\s\*]*?STDMETHODCALLTYPE\s+(\w+)\s*\(")
COMMENT = re.compile(r"/\*.*?\*/")


def interfaces(text):
    """Map interface name -> (iid, base, [methods in vtable order])."""
    lines = text.splitlines()
    out, pending = {}, None
    for i, line in enumerate(lines):
        m = MIDL.search(line)
        if m:
            pending = m.group(1)
            continue
        m = IFACE.match(line)
        if not m or pending is None:
            continue
        name, base = m.group(1), m.group(2)
        body, j = [], i + 2
        while j < len(lines) and not lines[j].strip().startswith("};"):
            body.append(lines[j])
            j += 1
        methods = []
        for raw in body:
            m = METHOD.search(COMMENT.sub("", raw))
            if m:
                methods.append(m.group(1))
        out[name] = (pending, base, methods)
        pending = None
    return out


def slots(all_ifaces, name, seen=None):
    """Slots as [(index, method, owning interface)], base interfaces first."""
    seen = seen or set()
    if name in seen:
        return []
    seen.add(name)
    iid, base, methods = all_ifaces[name]
    out = slots(all_ifaces, base, seen) if base in all_ifaces else []
    start = len(out)
    return out + [(start + k, meth, name) for k, meth in enumerate(methods)]


def main():
    with open(sys.argv[1], encoding="utf-8", errors="replace") as fh:
        text = fh.read()
    all_ifaces = interfaces(text)
    mode = sys.argv[2] if len(sys.argv) > 2 else "slots"
    rest = sys.argv[3:] if len(sys.argv) > 2 else []
    if mode not in ("slots", "iid", "consts"):
        mode, rest = "slots", [mode] + rest

    if mode == "consts":
        for pattern in rest:
            rx = re.compile(r"^const long (?P<name>\S*(?:%s)\S*)\s*=\s*(?P<value>-?\d+);" % pattern, re.M)
            for hit in rx.finditer(text):
                print(f"{hit['name']} = {hit['value']}")
        return

    if mode == "iid":
        for name in rest:
            entry = all_ifaces.get(name)
            if not entry:
                print(f"// !! {name} not found", file=sys.stderr)
                continue
            iid = entry[0].replace("-", "")
            print(f"iid{name} = windows.GUID{{0x{iid[0:8]}, 0x{iid[8:12]}, 0x{iid[12:16]}, "
                  f"[8]byte{{0x{iid[16:18]}, 0x{iid[18:20]}, 0x{iid[20:22]}, 0x{iid[22:24]}, "
                  f"0x{iid[24:26]}, 0x{iid[26:28]}, 0x{iid[28:30]}, 0x{iid[30:32]}}}}}")
        return

    for name in rest:
        entry = all_ifaces.get(name)
        if not entry:
            print(f"// !! {name} not found in header", file=sys.stderr)
            continue
        iid, base, _ = entry
        print(f"// {name} : public {base}")
        print(f'// IID = "{iid.upper()}"')
        for idx, meth, owner in slots(all_ifaces, name):
            mark = "" if owner == name else f"   (inherited from {owner})"
            print(f"//   vtable[{idx + 3:3d}] = {meth}{mark}")
        print()


if __name__ == "__main__":
    main()
