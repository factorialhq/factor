/*
  ui.js: the browser half of github.com/factorialhq/factor/ui, on window.ui. Datastar expressions the components render call into it
  (ui.actionHeaders(el, {}), ui.formToJson(el), ...), so load it before the page's Datastar runs.
*/
window.ui = {
  // what actionHeaders' header names start with, the server's own: the script tag's data-header-prefix (HeadAssetsProps)
  headerPrefix: document.currentScript?.dataset.headerPrefix ?? "",

  actionHeaders(element, baseHeaders = {}) {
    const h = (name) => window.ui.headerPrefix + name;
    // data-create-form on a form, or data-success-close on an element with an id: the server closes the enclosing
    // dialog once the write commits. A failed write leaves it open with what was typed, under its error toast.
    const createForm = element?.closest?.("form[data-create-form], [data-success-close][id]");
    if (createForm) baseHeaders = { ...baseHeaders, [h("create-form")]: createForm.id };
    // only a form has typed input to keep, so a failed write skips the page refresh for it alone: a confirm or bulk
    // action refused for stale state refreshes, so it shows the state that refused it.
    if (createForm?.matches("form[data-create-form]")) baseHeaders = { ...baseHeaders, [h("keep-input")]: "true" };
    // Only the form submission signals success. Pickers inside it issue their own requests.
    if (element?.matches?.("form[data-notify-write-success][id]")) {
      baseHeaders = { ...baseHeaders, [h("notify-form")]: element.id, [h("keep-input")]: "true" };
    }
    // data-success-redirect: go there once the write commits. A failed write stays put so its error toast shows.
    const redirect = element?.closest?.("[data-success-redirect]")?.dataset.successRedirect;
    if (redirect) {
      baseHeaders = { ...baseHeaders, [h("success-redirect")]: redirect };
    }
    const scope = element?.closest?.("[data-refresh-scope]");
    if (scope == null) return baseHeaders;

    const targetID = scope.dataset.refreshScopeTarget;
    if (!targetID) {
      throw new Error("data-refresh-scope-target is required when a data-refresh-scope URL is specified.");
    }

    const refreshURL = new URL(scope.dataset.refreshScope, window.location.href);
    if (refreshURL.origin !== window.location.origin) return baseHeaders;

    const headers = {
      ...baseHeaders,
      [h("refresh-scope-id")]: targetID,
      [h("refresh-scope-url")]: refreshURL.pathname + refreshURL.search,
    };
    if (scope.dataset.refreshScopeOnly === "true") {
      headers[h("refresh-scope-only")] = "true";
    }
    return headers;
  },

  // Run after formToJson's own fields, each as hook(form, data), to add what an app's forms send beyond plain inputs
  formToJsonHooks: [],

  // form to JSON content: named inputs, selects and textareas, then each of formToJsonHooks
  formToJson(f) {
    if (!(f instanceof HTMLFormElement)) {
      console.error("expected a form element got", f);
    }
    const inputs = f.querySelectorAll("input");
    const data = {};
    inputs.forEach((i) => {
      if (!i.name) return;
      if (i.type == "number") {
        data[i.name] = Number(i.value);
        return;
      }
      if (i.type == "checkbox") {
        data[i.name] = i.checked;
        return;
      }
      data[i.name] = i.value;
    });
    const selects = f.querySelectorAll("select");
    selects.forEach((s) => {
      if (!s.name) return;
      data[s.name] = s.value;
    });
    f.querySelectorAll("textarea").forEach((t) => {
      if (!t.name) return;
      data[t.name] = t.value;
    });
    // a list of ids, for any form that picks several things: wrap unnamed checkboxes whose values are the ids in
    // [data-create-ids="<json key>"], and the ticked ones are sent under that key, an empty list when none are
    f.querySelectorAll("[data-create-ids]").forEach((section) => {
      data[section.dataset.createIds] = Array.from(section.querySelectorAll("input[type=checkbox]:checked"), (box) => box.value);
    });
    this.formToJsonHooks.forEach((hook) => hook(f, data));
    return data;
  },
  encodeJSON(value) {
    const json = JSON.stringify(value);
    const bytes = new TextEncoder().encode(json);
    let binary = "";
    for (const b of bytes) {
      binary += String.fromCharCode(b);
    }
    const encoded = btoa(binary)
      .replace(/\+/g, "-")
      .replace(/\//g, "_")
      .replace(/=+$/g, "");
    return encoded;
  },
  buildUrlWithParam(shouldEncode, name, value) {
    value = shouldEncode ? this.encodeJSON(value) : value;
    const url = new URL(window.location.href);
    url.searchParams.set(name, value);
    return url;
  },
  setEncodedQueryParam(name, value) {
    const url = this.buildUrlWithParam(true, name, value);
    window.history.pushState(null, "", url);
  },

  // Arrow keys through every [data-arrow-list-root] under root, now and as they're added, each reset when a popover
  // inside it opens. Call once per root.
  initArrowLists(root) {
    if (root.dataset.arrowListsInitialized === "true") return;
    root.dataset.arrowListsInitialized = "true";

    const initialize = (pickerRoot) => {
      if (pickerRoot.dataset.arrowListInitialized === "true") return;
      pickerRoot.dataset.arrowListInitialized = "true";
      this.initArrowList(pickerRoot.id, pickerRoot.id, {
        activeClass: "bg-fill",
        focusActive: pickerRoot.dataset.arrowListFocusActive === "true",
      });
    };

    root.querySelectorAll("[data-arrow-list-root]").forEach(initialize);
    root.addEventListener("beforetoggle", (evt) => {
      if (evt.newState !== "open") return;
      const pickerRoot = evt.target.closest("[data-arrow-list-root]");
      if (pickerRoot == null || !root.contains(pickerRoot)) return;
      this.resetArrowList(pickerRoot.id);
    }, true);

    const observer = new MutationObserver((records) => {
      records.forEach((record) => {
        record.addedNodes.forEach((node) => {
          if (!(node instanceof Element)) return;
          if (node.matches("[data-arrow-list-root]")) initialize(node);
          node.querySelectorAll("[data-arrow-list-root]").forEach(initialize);
        });
      });
    });
    observer.observe(root, { childList: true, subtree: true });
  },

  // arrow list allows arrow key navigation on nodes labelled with 'data-arrow-item' attr.
  // it applies the active class, and when 'enter' is pressed will click the active element
  // TODO make this a datastar plugin
  initArrowList(rootId, inputId, opts = { activeClass: "underline" }) {
    const root = document.getElementById(rootId);
    if (root == null) {
      console.error(
        "arrow list initialization failed, root id not found. root id: ",
        rootId,
      );
      return;
    }
    const rootInput = document.getElementById(inputId);
    if (rootInput == null) {
      console.error(
        "arrow list initialization failed, root input id not found. input id: ",
        inputId,
      );
      return;
    }
    const activeClass = opts.activeClass ?? "underline";
    const previousKeys = opts.previousKeys ?? ["ArrowUp"];
    const nextKeys = opts.nextKeys ?? ["ArrowDown"];
    const focusActive = opts.focusActive ?? false;
    root.dataset.arrowActiveClass = activeClass;
    const visibleItems = () =>
      [...root.querySelectorAll("[data-arrow-item]")].filter(
        (item) => item.offsetParent !== null,
      );
    const setActiveItem = (activeItem) => {
      root
        .querySelectorAll("[data-arrow-item][data-arrow-active]")
        .forEach((item) => {
          item.classList.remove(activeClass);
          item.removeAttribute("data-arrow-active");
        });
      if (activeItem == null) return;
      activeItem.classList.add(activeClass);
      activeItem.setAttribute("data-arrow-active", "");
      if (focusActive) activeItem.focus();
      activeItem.scrollIntoView({ block: "nearest" });
    };

    if (focusActive) {
      // Keep arrow selection synced with focus.
      const syncActiveToFocus = (focusedElement) => {
        const focusedItem = focusedElement.closest("[data-arrow-item]");
        if (focusedItem != null && root.contains(focusedItem)) {
          setActiveItem(focusedItem);
        }
      };
      root.addEventListener(
        "focusin",
        (evt) => syncActiveToFocus(evt.target),
        true,
      );
      syncActiveToFocus(document.activeElement);
    }

    root.addEventListener("keydown", (evt) => {
      const key = evt.key;
      if ([...previousKeys, ...nextKeys].includes(key)) {
        evt.preventDefault();
        const trigger = evt.target;
        const popover = trigger.popoverTargetElement;
        if (key === "ArrowDown" && popover && root.contains(popover) &&
            !popover.matches(":popover-open")) {
          trigger.click();
          if (!popover.matches(":popover-open")) return;
          // Collection pickers load their rows after opening.
          const first = visibleItems()[0];
          if (first) {
            setActiveItem(first);
            return;
          }
          const observer = new MutationObserver(() => {
            const first = visibleItems()[0];
            if (!first) return;
            setActiveItem(first);
            stopWaiting();
          });
          const stopWaiting = () => {
            observer.disconnect();
            popover.removeEventListener("beforetoggle", stopWaiting);
          };
          popover.addEventListener("beforetoggle", stopWaiting);
          observer.observe(popover, { childList: true, subtree: true });
          return;
        }
        const items = visibleItems();
        if (items.length === 0) return;
        // Start from the active or focused item, then move and wrap.
        const currentItem =
          items.find((item) => item.hasAttribute("data-arrow-active")) ??
          items.find((item) => item.contains(document.activeElement));
        const currentIndex = items.indexOf(currentItem);
        const direction = nextKeys.includes(key) ? 1 : -1;
        const nextIndex = currentIndex === -1
          ? direction === 1 ? 0 : items.length - 1
          : (currentIndex + direction + items.length) % items.length;

        setActiveItem(items[nextIndex]);
      }
      if (key == "Enter") {
        const items = visibleItems();
        const activeItem = items.find((item) =>
          item.hasAttribute("data-arrow-active"),
        );
        const eventItem = evt.target.closest("[data-arrow-item]");
        // stop here so a search bar inside the list doesn't also run its own query
        const pick = (item) => {
          evt.preventDefault();
          evt.stopPropagation();
          item.click();
        };
        if (eventItem != null && root.contains(eventItem)) {
          pick(eventItem);
          return;
        }
        if (activeItem != null) {
          pick(activeItem);
          return;
        }
        if (items.length == 1) {
          pick(items[0]);
        }
      }
    }, true);
  },
  resetArrowList(rootId, opts = {}) {
    const root = document.getElementById(rootId);
    if (root == null) {
      console.error(
        "arrow list initialization failed, root id not found. root id: ",
        rootId,
      );
      return;
    }
    const activeClass =
      opts.activeClass ?? root.dataset.arrowActiveClass ?? "underline";
    const activeItems = root.querySelectorAll(
      "[data-arrow-item][data-arrow-active]",
    );
    activeItems.forEach((item) => {
      item.classList.remove(activeClass);
      item.removeAttribute("data-arrow-active");
    });
    if (opts.activateFirst) {
      // the first one showing, so a filtered list activates its top match. A dialog reset before it
      // opens shows none, and falls back to the first.
      const items = [...root.querySelectorAll("[data-arrow-item]")];
      const firstItem =
        items.find((item) => item.offsetParent !== null) ?? items[0];
      if (firstItem != null) {
        firstItem.classList.add(activeClass);
        firstItem.setAttribute("data-arrow-active", "");
      }
    }
  },
  // a collection row's click as the selection it makes, {selectedIds, selectionAnchorId}: toggles the row, or with
  // shift held (allowRange) adds the visible rows from the anchor to it. A click on a link inside the row selects nothing.
  collectionSelectionFromEvent(
    evt,
    subjectId,
    selectedIds,
    visibleIds,
    selectionAnchorId,
    allowRange,
  ) {
    if (evt.target.closest("a")) return null;

    if (allowRange && evt.shiftKey) {
      const anchorIndex = visibleIds.indexOf(selectionAnchorId);
      const subjectIndex = visibleIds.indexOf(subjectId);
      if (anchorIndex !== -1 && subjectIndex !== -1) {
        const start = Math.min(anchorIndex, subjectIndex);
        const end = Math.max(anchorIndex, subjectIndex);
        const rangeIds = visibleIds.slice(start, end + 1);
        return {
          selectedIds: [
            ...selectedIds,
            ...rangeIds.filter((id) => !selectedIds.includes(id)),
          ],
          selectionAnchorId,
        };
      }
    }

    return {
      selectedIds: selectedIds.includes(subjectId)
        ? selectedIds.filter((id) => id !== subjectId)
        : [...selectedIds, subjectId],
      selectionAnchorId: subjectId,
    };
  },

  // paints selectedIds onto the [data-collection-row]s under collectionBody: each row's data-selected and its checkbox
  syncCollectionSelection(collectionBody, selectedIds) {
    if (!collectionBody) return;
    collectionBody.querySelectorAll("[data-collection-row]").forEach((row) => {
      const selected = selectedIds.includes(row.dataset.collectionId);
      row.dataset.selected = selected ? "true" : "false";
      const checkbox = row.querySelector(
        "[data-collection-selection-checkbox]",
      );
      checkbox?.setAttribute("aria-checked", selected ? "true" : "false");
      checkbox?.classList.toggle("is-selected", selected);
      checkbox?.classList.toggle("!border-blue-600", selected);
      checkbox?.classList.toggle("!bg-blue-600", selected);
    });
  },
};
