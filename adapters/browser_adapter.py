"""Browser adapter: reads the focused browser page's structure via the
Chrome DevTools Protocol (CDP) and emits a Twin DSL fragment for the
window's content.

Everything the page shows is outside content, so the fragment's page
root carries trust=untrusted (the twin inherits it downward). Canvas,
video, SVG and iframes cannot be read as structure: they become
`opaque` with a `reason`, never a guess.

Usage:
    browser_adapter.py --cdp http://127.0.0.1:9777 \
        --socket /run/albireo/twin.sock --window w1 [--watch N]

With --watch N it re-reads the page every N seconds and pushes the new
fragment (content changes arrive as twin deltas); without it, one
snapshot is sent and the process exits.
"""

import argparse
import asyncio
import json
import sys
import urllib.request

import websockets

from common import dsl_escape, dsl_value, send_fragment

# The DOM walker evaluated in the page. It produces a JSON tree of raw
# structure; role mapping and DSL emission live here in Python so they
# are unit-testable without a browser (see tests/test_browser_mapping.py).
WALKER_JS = r"""
(() => {
  const active = document.activeElement;
  function label(el) {
    return (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('title'))) || '';
  }
  function ownText(el) {
    let out = '';
    for (const n of el.childNodes) {
      if (n.nodeType === Node.TEXT_NODE) out += n.textContent;
    }
    return out.trim();
  }
  function walk(el, depth) {
    if (depth > 12) return null;
    const tag = el.tagName.toUpperCase();
    let style;
    try { style = getComputedStyle(el); } catch (e) { return null; }
    if (style.display === 'none' || style.visibility === 'hidden') return null;
    const SKIP = new Set(['OPTION', 'SCRIPT', 'STYLE', 'NOSCRIPT',
                          'TEMPLATE', 'LINK', 'META', 'TITLE', 'HEAD',
                          'DATALIST', 'SLOT']);
    const PASSTHROUGH = new Set(['THEAD', 'TBODY', 'TFOOT']);
    if (PASSTHROUGH.has(tag)) {
      const kids = [];
      for (const c of el.children) {
        const sub = walk(c, depth + 1);
        if (sub) kids.push(sub);
      }
      return { tag: 'CONTAINER', text: '', label: '', focused: false,
               children: kids };
    }
    if (SKIP.has(tag)) return null;
    const node = {
      tag: tag,
      text: ownText(el),
      label: label(el),
      focused: el === active,
      children: [],
    };
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') {
      // The control's name: aria-label, title, or its <label>.
      let name = node.label;
      if (!name) {
        const lab = el.closest('label') ||
          (el.id ? document.querySelector(`label[for="${CSS.escape(el.id)}"]`) : null);
        if (lab) {
          const parts = [];
          const take = (parent) => {
            for (const n of parent.childNodes) {
              if (n.nodeType === Node.TEXT_NODE) parts.push(n.textContent);
              else if (n.nodeType === Node.ELEMENT_NODE &&
                       !/^(INPUT|SELECT|TEXTAREA|BUTTON)$/.test(n.tagName)) {
                take(n);
              }
            }
          };
          take(lab);
          name = parts.join(' ').replace(/\s+/g, ' ').trim();
        }
      }
      node.label = name;
    }
    if (tag === 'INPUT' || tag === 'TEXTAREA') {
      node.inputType = (el.getAttribute('type') || 'text').toLowerCase();
      node.value = el.type === 'password' ? null : el.value;
      node.disabled = el.disabled === true;
      node.checked = el.checked === true;
    }
    if (tag === 'SELECT') {
      node.value = el.selectedOptions.length ? el.selectedOptions[0].textContent.trim() : '';
    }
    if (tag === 'A' && el.getAttribute('href')) node.href = true;
    if (tag === 'IMG') node.alt = el.getAttribute('alt') || '';
    if (tag === 'BUTTON') node.disabled = el.disabled === true;
    for (const child of el.children) {
      const sub = walk(child, depth + 1);
      if (sub) node.children.push(sub);
    }
    return node;
  }
  const body = document.body ? walk(document.body, 0) : null;
  const title = document.title || '';
  return JSON.stringify({ title: title, body: body });
})()
"""

# Roles (§2 vocabulary — never invented): every element maps to one of
# the twenty, or is skipped when it carries nothing, or becomes opaque.
TEXT_TAGS = {"P", "BLOCKQUOTE", "FIGCAPTION", "LABEL", "PRE", "TIME"}
GROUP_TAGS = {"DIV", "SECTION", "ARTICLE", "MAIN", "NAV", "HEADER", "FOOTER",
              "FORM", "ASIDE", "FIELDSET", "HGROUP", "FIGURE"}

# One id letter per role — ids are `[a-z][0-9]+` and stable within a read.
ID_LETTER = {
    "page": "p", "group": "z", "heading": "h", "text": "x", "link": "k",
    "button": "b", "field": "e", "check": "c", "choice": "d", "list": "l",
    "item": "i", "table": "a", "row": "r", "cell": "n", "image": "g",
    "menu": "m", "tab": "u", "term": "q", "opaque": "o", "win": "w",
}


class Ids:
    def __init__(self):
        self.counters = {}

    def next(self, role):
        n = self.counters.get(role, 0) + 1
        self.counters[role] = n
        return f"{ID_LETTER[role]}{n}"


def map_dom(node, ids, is_root=False):
    """Raw DOM node (from the walker) → list of
    (role, id, title, attrs, children) tuples — a list because some
    elements (a wrapping <label>) splice their children upward.
    """
    tag = node["tag"]
    attrs = []
    if node.get("focused"):
        attrs.append("focused")
    if node.get("disabled"):
        attrs.append("disabled")
    children = []
    for child in node["children"]:
        children.extend(map_dom(child, ids))

    def one(role, title):
        return (role, ids.next(role), title, list(attrs), children)

    if tag in ("H1", "H2", "H3", "H4", "H5", "H6"):
        return [one("heading", node["text"] or node["label"])]
    if tag == "A":
        return [one("link", node["text"] or node["label"])]
    if tag == "BUTTON":
        return [one("button", node["text"] or node["label"])]
    if tag == "INPUT" and node.get("inputType") == "button":
        return [one("button", node["label"])]
    if tag == "INPUT" and node.get("inputType") in ("checkbox", "radio"):
        if node.get("checked"):
            attrs.append("checked")
        return [one("check", node["label"])]
    if tag in ("INPUT", "TEXTAREA", "SELECT"):
        role = "choice" if tag == "SELECT" else "field"
        if tag == "INPUT" and node.get("inputType") == "password":
            attrs.append("masked")
        elif node.get("value"):
            attrs.append(("value", node["value"]))
        return [one(role, node["label"] or node["text"])]
    if tag == "CONTAINER":
        return children
    if tag == "LABEL":
        # The control inside already carries this label as its title;
        # splice the controls upward, drop the text.
        return children
    if tag == "TABLE":
        return [one("table", None)]
    if tag == "TR":
        return [one("row", None)]
    if tag in ("TD", "TH"):
        return [one("cell", node["text"])]
    if tag in ("UL", "OL"):
        return [one("list", None)]
    if tag == "LI":
        return [one("item", node["text"] or node["label"])]
    if tag == "IMG":
        return [one("image", node.get("alt") or "image")]
    if tag == "CANVAS":
        attrs.append("reason=canvas")
        return [one("opaque", None)]
    if tag == "VIDEO":
        attrs.append("reason=video")
        return [one("opaque", None)]
    if tag in ("SVG", "EMBED", "OBJECT"):
        attrs.append("reason=graphic")
        return [one("opaque", None)]
    if tag == "IFRAME":
        attrs.append("reason=frame")
        return [one("opaque", None)]
    if tag in TEXT_TAGS:
        if not (node["text"] or node["label"]) and not children:
            return []
        return [one("text", node["text"] or node["label"])]
    if tag in GROUP_TAGS or is_root:
        if not children:
            if node["text"]:
                return [one("text", node["text"])]
            return []
        if is_root:
            return children
        return [one("group", node["label"] or None)]
    if children:
        return [one("group", node["label"] or None)]
    if node["text"]:
        return [one("text", node["text"])]
    return []


def emit_node(node, depth):
    """(role, id, title, attrs, children) → DSL node lines."""
    role, nid, title, attrs, children = node
    parts = ["  " * depth + role, nid]
    if title:
        parts.append(dsl_escape(title))
    for attr in attrs:
        if isinstance(attr, tuple):
            parts.append(f"value={dsl_value(attr[1])}")
        else:
            parts.append(attr)
    lines = [" ".join(parts)]
    for child in children:
        lines.append(emit_node(child, depth + 1))
    return "\n".join(lines)


def dom_to_fragment(dom_json, root_attrs=("src=adapter", "trust=untrusted")):
    """The walker's JSON → one Twin DSL fragment (a `page` root)."""
    dom = json.loads(dom_json)
    ids = Ids()
    body = dom.get("body")
    children = []
    if body:
        for child in body["children"]:
            children.extend(map_dom(child, ids))
    # The page root: structure from the body, trust inherited downward.
    page_id = ids.next("page")
    lines = [f"page {page_id} " + " ".join(root_attrs)]
    for child in children:
        lines.append(emit_node(child, 1))
    return "\n".join(lines) + "\n"


class Cdp:
    """Minimal CDP client: JSON-RPC over the page's DevTools websocket."""

    def __init__(self, base):
        self.base = base.rstrip("/")

    def _page_ws_url(self):
        targets = json.load(urllib.request.urlopen(f"{self.base}/json/list"))
        for t in targets:
            if t.get("type") == "page":
                return t["webSocketDebuggerUrl"]
        raise RuntimeError("no page target in the CDP endpoint")

    async def read_dom(self):
        ws_url = self._page_ws_url()
        async with websockets.connect(ws_url, max_size=16 * 1024 * 1024) as ws:
            await ws.send(json.dumps({
                "id": 1,
                "method": "Runtime.evaluate",
                "params": {"expression": WALKER_JS, "returnByValue": True},
            }))
            reply = json.loads(await asyncio.wait_for(ws.recv(), timeout=15))
            result = reply["result"]["result"]
            if result.get("type") == "string":
                return result["value"]
            raise RuntimeError(f"CDP evaluate did not return a string: {result}")


async def run(args):
    cdp = Cdp(args.cdp)
    while True:
        dom = await cdp.read_dom()
        fragment = dom_to_fragment(dom)
        if args.socket:
            send_fragment(args.socket, args.window, fragment)
        else:
            sys.stdout.write(fragment)
        if not args.watch:
            break
        await asyncio.sleep(args.watch)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cdp", required=True, help="CDP http endpoint, e.g. http://127.0.0.1:9777")
    parser.add_argument("--socket", help="twin service unix socket")
    parser.add_argument("--window", default="w1", help="twin window id this adapter owns")
    parser.add_argument("--watch", type=float, help="re-read every N seconds")
    args = parser.parse_args()
    asyncio.run(run(args))


if __name__ == "__main__":
    main()
