/*
  Presence: where others are on what this page shows, and telling them where we are. The server half is the app's: it
  takes the posts at the script tag's data-presence-url (default /presence), {tab, key, target, seq}, and sends each
  presence back down the page's live connection as a ui.PresenceMark.

  An element showing what presence can be on is a host: data-presence-key names it (a table, a task's data fields), and
  its layer ([data-presence-layer], skipped by morphs) holds the rings laid over what others are on. A part of it they
  can be on is a target: [data-presence-target], or what the host's presenceResolve(target) finds (a grid's cells).

  Going out: a focus inside a target is posted, or a grid says so itself (focus/blur). Coming in: the live connection
  appends each presence to the inbox (ui.PresenceMark), the latest of each person replacing theirs.
*/
(() => {
  // where focus changes are posted
  const POST_URL = document.currentScript?.dataset.presenceUrl || "/presence";
  // this page, which its live connection and posts name (window.presence.tab)
  const tab = crypto.randomUUID();
  // a focus moving cell to cell is posted once it rests this long, and at least this often while it keeps moving
  const POST_DELAY_MS = 200;
  const POST_MAX_WAIT_MS = 1000;

  // ---- going out --------------------------------------------------------------------------------

  let current = { key: "", target: "" };
  let posted = { key: "", target: "" };
  let seq = 0;
  let timer = null;
  // when the focus started moving since the last post, see schedule
  let movingSince = 0;

  function focus(key, target) {
    if (!key) return;
    current = { key, target: target || "" };
    schedule();
  }

  // off key, unless already somewhere else
  function blur(key) {
    if (current.key !== key) return;
    current = { key, target: "" };
    schedule();
  }

  // each move puts the post off again, so holding Tab across a grid posts where it stops, not each cell it passes
  function schedule() {
    const now = performance.now();
    if (timer == null) movingSince = now;
    clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      post(false);
    }, Math.max(0, Math.min(POST_DELAY_MS, movingSince + POST_MAX_WAIT_MS - now)));
  }

  function post(again) {
    if (!current.key) return;
    if (!again && current.key === posted.key && current.target === posted.target) return;
    // nothing to take back when it never showed
    if (!again && !current.target && posted.key !== current.key) return;
    posted = { ...current };
    seq += 1;
    fetch(POST_URL, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ tab, key: current.key, target: current.target, seq }),
    }).catch(() => {});
  }

  document.addEventListener("focusin", (evt) => {
    const el = evt.target.closest?.("[data-presence-target]");
    const host = el?.closest("[data-presence-key]");
    if (host) focus(host.dataset.presenceKey, el.dataset.presenceTarget);
  });
  document.addEventListener("focusout", (evt) => {
    const el = evt.target.closest?.("[data-presence-target]");
    const host = el?.closest("[data-presence-key]");
    if (!host || el.contains(evt.relatedTarget)) return;
    if (current.target === el.dataset.presenceTarget) blur(host.dataset.presenceKey);
  });

  /*
    A post before the page's live connection reached the server is dropped there (no tab to show it on), so once the
    connection is answered after (re)connecting, the focus is posted again. A (re)connecting page forgets the others'
    presence: it missed whoever left while it was away, and the server sends it what's on its keys now (see joinTab).
  */
  let connecting = true;
  document.addEventListener("datastar-fetch", (evt) => {
    if (evt.detail?.el?.id !== "live-page-connection") return;
    if (evt.detail.type === "started") {
      connecting = true;
      others.clear();
      refresh();
    } else if (evt.detail.type === "datastar-patch-elements" && connecting) {
      connecting = false;
      if (current.target) post(true);
    }
  });

  // ---- coming in --------------------------------------------------------------------------------

  // each person's presence by its id: { key, target, name, color, at }
  const others = new Map();
  let order = 0;

  function inbox(el) {
    const drain = () => {
      for (const mark of el.querySelectorAll("template[data-presence]")) {
        const { presence: id, key, target, name, color } = mark.dataset;
        if (target) others.set(id, { key, target, name, color, at: ++order });
        else others.delete(id);
        mark.remove();
      }
      refresh();
    };
    new MutationObserver(drain).observe(el, { childList: true });
    drain();
  }

  // the hosts watched for changes that move what they show, while presence shows in them
  const watched = new Map();
  let frame = null;

  function refresh() {
    if (frame == null) frame = requestAnimationFrame(render);
  }

  function render() {
    frame = null;
    const byKey = new Map();
    for (const [id, p] of others) {
      if (!byKey.has(p.key)) byKey.set(p.key, []);
      byKey.get(p.key).push({ id, ...p });
    }
    const hosts = new Set(document.querySelectorAll("[data-presence-key]"));
    for (const host of hosts) renderHost(host, byKey.get(host.dataset.presenceKey) ?? []);
    for (const [host, observers] of watched) {
      if (!hosts.has(host) || !byKey.has(host.dataset.presenceKey)) {
        observers.forEach((o) => o.disconnect());
        watched.delete(host);
      }
    }
  }

  function layerOf(host) {
    for (const layer of host.querySelectorAll("[data-presence-layer]")) {
      if (layer.closest("[data-presence-key]") === host) return layer;
    }
    return null;
  }

  function targetIn(host, target) {
    if (host.presenceResolve) return host.presenceResolve(target);
    if (host.dataset.presenceTarget === target) return host;
    for (const el of host.querySelectorAll(`[data-presence-target="${CSS.escape(target)}"]`)) {
      if (el.closest("[data-presence-key]") === host) return el;
    }
    return null;
  }

  // one ring per target, labeled with everyone on it, the latest first
  function renderHost(host, present) {
    const layer = layerOf(host);
    if (!layer) return;
    const byTarget = new Map();
    for (const p of present.sort((a, b) => b.at - a.at)) {
      if (!byTarget.has(p.target)) byTarget.set(p.target, []);
      byTarget.get(p.target).push(p);
    }
    const keep = new Set();
    const origin = layer.getBoundingClientRect();
    for (const [target, people] of byTarget) {
      const el = targetIn(host, target);
      if (!el) continue;
      const lead = people[0];
      let ring = layer.querySelector(`:scope > [data-ring="${CSS.escape(lead.id)}"]`);
      if (!ring) {
        ring = document.createElement("div");
        ring.className = "presence-ring";
        ring.dataset.ring = lead.id;
        ring.append(Object.assign(document.createElement("div"), { className: "presence-labels" }));
        layer.append(ring);
      }
      keep.add(ring);
      const r = el.getBoundingClientRect();
      setStyle(ring, {
        "--presence-color": lead.color,
        top: `${r.top - origin.top}px`,
        left: `${r.left - origin.left}px`,
        width: `${r.width}px`,
        height: `${r.height}px`,
      });
      const labels = ring.firstElementChild;
      const names = people.map((p) => p.name + "\u0000" + p.color).join("\u0001");
      if (labels.dataset.names !== names) {
        labels.dataset.names = names;
        labels.replaceChildren(
          ...people.map((p) => {
            const label = document.createElement("span");
            label.className = "presence-label";
            label.style.setProperty("--presence-color", p.color);
            label.textContent = p.name;
            return label;
          }),
        );
      }
    }
    for (const ring of [...layer.children]) if (!keep.has(ring)) ring.remove();
    if (keep.size > 0) watch(host);
    watched.get(host)?.[0].takeRecords();
  }

  // writes only what changed, so a render that moved nothing changes nothing an observer sees
  function setStyle(el, styles) {
    for (const [name, value] of Object.entries(styles)) {
      if (el.style.getPropertyValue(name) !== value) el.style.setProperty(name, value);
    }
  }

  function watch(host) {
    if (watched.has(host)) return;
    const mutations = new MutationObserver(refresh);
    mutations.observe(host, { childList: true, subtree: true, characterData: true });
    const resizes = new ResizeObserver(refresh);
    resizes.observe(host);
    watched.set(host, [mutations, resizes]);
  }

  window.addEventListener("resize", refresh);

  window.presence = { tab, focus, blur, inbox, refresh };
})();
