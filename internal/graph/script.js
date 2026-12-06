(() => {
  const svg = document.documentElement;
  const model = JSON.parse(document.getElementById('graph-data').textContent);
  const files = model.files || [];
  const overview = document.getElementById('overview');
  const footer = document.getElementById('footer');
  const drawer = document.getElementById('drawer');
  const title = document.getElementById('drawer-title');
  const statusSummary = document.getElementById('status-summary');
  const statusSource = document.getElementById('status-source');
  const viewControl = document.getElementById('controls-view-mode');
  const labelControl = document.getElementById('controls-label-mode');
  const box = document.getElementById('drawer-json');
  const ns = 'http://www.w3.org/2000/svg';
  const html = 'http://www.w3.org/1999/xhtml';
  const originalHeight = Number(svg.getAttribute('viewBox').split(/\s+/)[3]);
  const origFooterTop = Number(footer.dataset.top || 0);
  const footerHeight = Number(footer.dataset.bottom || 0) - origFooterTop;
  let currentFooterBottom = Number(footer.dataset.bottom || 0);
  let currentOverviewHeight = originalHeight;
  const initialView = model.view === 'stack' ? 'stack' : 'events';
  const altView = initialView === 'stack' ? 'events' : 'stack';
  let activeView = initialView;
  files.forEach(file => { file.roots ||= []; file.altRoots ||= []; file.scopes ||= []; });
  const viewState = {
    [initialView]: {
      frames: model.frames || [],
      roots: files.map(f => f.roots),
      elements: [],
      base: [],
      built: true,
      prefix: 'frame',
    },
    [altView]: {
      frames: model.altFrames || [],
      roots: files.map(f => f.altRoots),
      elements: [],
      base: [],
      built: false,
      prefix: 'alt-frame',
    },
  };
  let frames = viewState[initialView].frames;
  let elements = viewState[initialView].elements;
  let base = viewState[initialView].base;
  for (const el of overview.querySelectorAll('.flame-frame[data-frame]')) {
    const id = Number(el.dataset.frame);
    if (!Number.isInteger(id) || id < 0) continue;
    elements[id] = el;
    base[id] = { y: Number(el.querySelector('rect').getAttribute('y')) };
  }
  let zoom = null, selected = null, timeline = null, timelineGroup = null;
  let query = '', raw = '', page = 0, rows = [], picker = null, trigger = null;
  let message = 'Click a frame to inspect';
  let labelMode = 'Event';
  let timelineLabels = [];
  let geometry = [];
  let filterControl, ruleFilterControl, hideControl, proofControl, verdict = '', ruleFilter = '', hidePass = false, proofOnly = false;
  function activate(el, action) {
    el.addEventListener('click', action);
    el.addEventListener('keydown', e => {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); action(e); }
    });
  }
  function visible(file, scope) {
    if (!scope) return false;
    if (ruleFilter && (scope.rules || {})[ruleFilter] !== verdict) return false;
    if (!ruleFilter && verdict && (scope.verdict || 'Unrated') !== verdict) return false;
    return !(hidePass && scope.verdict === 'PASS');
  }
  function refs(frame) {
    if (proofOnly && frame.synthetic === 'unresolved') {
      const scopes = new Set();
      for (const id of frame.children || []) {
        for (const ref of refs(frames[id])) scopes.add(ref.scope);
      }
      return (frame.refs || []).filter(ref => scopes.has(ref.scope));
    }
    return (frame.refs || []).filter(ref => {
      const file = files[frame.file], scope = file.scopes[ref.scope];
      if (!visible(file, scope)) return false;
      if (!proofOnly) return true;
      if (ref.event < 0) return false;
      return Boolean(scope.events[ref.event].flags & 8);
    });
  }
  function weight(frame) {
    if (proofOnly && frame.synthetic === 'unresolved') {
      return (frame.children || []).reduce((sum, id) => sum + weight(frames[id]), 0);
    }
    return refs(frame).reduce((sum, ref) => sum + ref.weight, 0);
  }
  // frameSignatures is the same (func, file) distribution the Go side computes,
  // but restricted to the refs that survive the active Verdict / Rule / Hide
  // PASS filter, so search and Hover never report a signature that only occurs
  // in a hidden scope. The cache is reset whenever a filter can change refs().
  let signatureCache = new WeakMap();
  function invalidateSignatures() { signatureCache = new WeakMap(); }
  function isCodeFrame(frame) {
    return frame.synthetic === 'call';
  }
  function refEvent(frame, ref) {
    return files[frame.file].scopes[ref.scope].events[ref.event];
  }
  function frameSignatures(frame) {
    const cached = signatureCache.get(frame);
    if (cached) return cached;
    const groups = new Map();
    let unannotated = 0;
    for (const ref of refs(frame)) {
      if (ref.event < 0) continue;
      const src = refEvent(frame, ref).src;
      if (!src || !src.func) { unannotated++; continue; }
      const key = `${src.func}\u0000${src.file || ''}`;
      let entry = groups.get(key);
      if (!entry) { entry = { func: src.func, file: src.file || '', line: 0, count: 0, mixed: false }; groups.set(key, entry); }
      entry.count++;
      if (src.line > 0) {
        if (entry.line === 0 && !entry.mixed) entry.line = src.line;
        else if (entry.line !== src.line) { entry.line = 0; entry.mixed = true; }
      } else { entry.line = 0; entry.mixed = true; }
    }
    const order = (a, b) => b.count - a.count || (a.func < b.func ? -1 : a.func > b.func ? 1 : 0) || (a.file < b.file ? -1 : a.file > b.file ? 1 : 0);
    const result = { signatures: [...groups.values()].sort(order), unannotated };
    signatureCache.set(frame, result);
    return result;
  }
  function name(frame) {
    const label = frame.name || '(unnamed event)';
    return frame.ordinal ? `${label} #${frame.ordinal}` : label;
  }
  const fmtNum = n => Number(n.toPrecision(6));
  function colorFrame(node, severity, ratio, violation) {
    const status = violation ? 'fail' : severity.toLowerCase() || 'unrated';
    for (const key of ['fail', 'insuf', 'pass', 'unrated']) {
      node.classList.toggle('status-' + key, key === status);
    }
    node.classList.toggle('violation', violation);
    node.style.setProperty('--ratio', severity ? ratio.toFixed(4) : violation ? '1' : '0');
  }
  const utf8 = new TextEncoder();
  function nameSeed(name) {
    let hash = 2166136261;
    for (const byte of utf8.encode(name)) hash = Math.imul(hash ^ byte, 16777619) >>> 0;
    return ((hash % 10000) / 10000).toFixed(4);
  }
  function fit(text, width) {
    const limit = Math.floor(Math.max(0, width - 8) / 7);
    if (limit < 2) return '';
    const chars = Array.from(text);
    return chars.length <= limit ? text : chars.slice(0, limit - 1).join('') + '…';
  }
  function fitLabel(text, value, width, suffix = '', atomic = false, keepTail = false) {
    const measure = (part, extra) => { text.textContent = part + extra; return text.getComputedTextLength(); };
    if (measure(value, suffix) <= width - 8) return;
    if (atomic) { text.textContent = ''; return; }
    const chars = Array.from(value);
    const shorten = count => keepTail ? '…' + chars.slice(chars.length - count).join('') : chars.slice(0, count).join('') + '…';
    let low = 0, high = chars.length - 1;
    while (low < high) {
      const mid = Math.ceil((low + high) / 2);
      if (measure(shorten(mid), suffix) <= width - 8) low = mid; else high = mid - 1;
    }
    if ((!keepTail && low === 0) || measure(shorten(low), suffix) > width - 8) text.textContent = '';
  }
  // Event labels show the event name plus a lightly styled primary signature
  // on wide frames; Signature labels show the primary signature itself. Both
  // modes share one getComputedTextLength based truncation, so a long signature
  // is shortened to the remaining room instead of being dropped whole.
  const wideFrame = 220;
  function signatureText(primary, extra) {
    return `${primary}${extra > 0 ? ` (+${extra})` : ''}`;
  }
  function setParts(text, parts) {
    text.textContent = '';
    for (const part of parts) {
      if (!part.value) continue;
      const tspan = svgNode('tspan', part.className ? { class: part.className } : {});
      tspan.textContent = part.prefix + part.value;
      text.append(tspan);
    }
  }
  function truncatePart(text, shown, part, width) {
    const limit = width - 8, chars = Array.from(part.value);
    const measure = value => { setParts(text, shown.concat([{ ...part, value }])); return text.getComputedTextLength(); };
    let low = 0, high = chars.length;
    while (low < high) {
      const mid = Math.ceil((low + high) / 2);
      if (measure(chars.slice(0, mid).join('') + '…') <= limit) low = mid; else high = mid - 1;
    }
    if (low === 0) return null;
    return { ...part, value: chars.slice(0, low).join('') + '…' };
  }
  function applyFrameLabel(text, parts, width) {
    text.textContent = '';
    const shown = [];
    const limit = width - 8;
    for (const part of parts) {
      if (!part.value) continue;
      setParts(text, shown.concat([part]));
      if (text.getComputedTextLength() <= limit) { shown.push(part); continue; }
      const trimmed = truncatePart(text, shown, part, width);
      if (trimmed) shown.push(trimmed);
      break;
    }
    setParts(text, shown);
  }
  function stackLabelParts(frame, line) {
    const { func, file } = frame.location;
    if (file) return [func || '', func ? '@' : '', line ? `${file}:${line}` : file];
    if (line) return [func || '', func ? ' · ' : '', `line ${line}`];
    return [frame.name, '', ''];
  }
  function stackLabel(frame, line) {
    return stackLabelParts(frame, line).join('');
  }
  function fitStackLabel(text, frame, line, width) {
    const [func, separator, location] = stackLabelParts(frame, line);
    const measure = value => { text.textContent = value; return text.getComputedTextLength(); };
    const full = func + separator + location;
    const limit = width - 8;
    if (measure(full) <= limit) return;
    if (!separator) {
      fitLabel(text, full, width, '', false, true);
      return;
    }
    const available = limit - measure(separator);
    const fullFunc = measure(func), fullLocation = measure(location), ellipsis = measure('…');
    const minFunc = Math.min(ellipsis, fullFunc), minLocation = Math.min(ellipsis, fullLocation);
    if (available < minFunc + minLocation) {
      text.textContent = '';
      return;
    }
    const functionWidth = Math.min(fullFunc, available - minLocation, Math.max(minFunc, available / 2, available - fullLocation));
    fitLabel(text, func, functionWidth + 8, '', false, true);
    const shortFunc = text.textContent;
    fitLabel(text, location, available - functionWidth + 8, '', false, true);
    text.textContent = shortFunc + separator + text.textContent;
  }
  function commonStackLine(visibleRefs) {
    const line = visibleRefs[0]?.line;
    return line && visibleRefs.every(ref => ref.line === line) ? line : '';
  }
  function renderFrameLabel(frame, text, width, stackLine = '') {
    if (frame.ordinal > 1) { fitLabel(text, `#${frame.ordinal}`, width, '', true); return; }
    const name = frame.name || '(unnamed event)';
    const ordinal = frame.ordinal ? ' #1' : '';
    if (isCodeFrame(frame)) {
      fitStackLabel(text, frame, stackLine, width);
      return;
    }
    const list = frameSignatures(frame).signatures, primary = list[0], extra = Math.max(0, list.length - 1);
    if (labelMode === 'Signature') {
      if (!primary) { fitLabel(text, name, width, ordinal); return; }
      fitLabel(text, signatureText(primary.func, extra), width, ordinal);
      return;
    }
    if (!primary || width < wideFrame) { fitLabel(text, name, width, ordinal); return; }
    applyFrameLabel(text, [
      { prefix: '', value: name + ordinal },
      { prefix: ' · ', value: signatureText(primary.func, extra), className: 'frame-sig' },
    ], width);
  }
  function updateFrame(id, x, width, shown, ancestor) {
    const frame = frames[id], el = elements[id], rect = el.querySelector('rect');
    el.style.display = shown ? '' : 'none';
    el.classList.toggle('dim', ancestor);
    el.classList.toggle('selected', selected === id);
    const matched = !!query && frameMatches(id);
    el.classList.toggle('match', matched);
    el.style.opacity = query && !matched ? '0.2' : '';
    if (!shown) return;
    rect.setAttribute('x', x); rect.setAttribute('width', width);
    geometry[id] = { x, width };
    const visibleRefs = refs(frame), scopeIDs = new Set(visibleRefs.map(ref => ref.scope));
    const scopeList = [...scopeIDs].map(index => files[frame.file].scopes[index]);
    const violation = !isCodeFrame(frame) && visibleRefs.some(ref => ref.event >= 0 && (files[frame.file].scopes[ref.scope].events[ref.event].flags & 4));
    const counts = { FAIL: 0, INSUF: 0, PASS: 0 };
    for (const scope of scopeList) if (scope.verdict) counts[scope.verdict]++;
    const severity = ['FAIL', 'INSUF', 'PASS'].find(key => counts[key]) || '';
    colorFrame(el, severity, severity ? counts[severity] / scopeIDs.size : 0, violation);
    el.classList.toggle('incomplete', scopeList.some(scope => scope.incomplete));
    const stackLine = isCodeFrame(frame) ? commonStackLine(visibleRefs) : '';
    const fullLabel = isCodeFrame(frame) ? stackLabel(frame, stackLine) : name(frame);
    el.setAttribute('aria-label', `${fullLabel} ${frame.kind}, ${scopeIDs.size} scopes`);
    if (isCodeFrame(frame)) el.querySelector('title').textContent = fullLabel;
    let text = el.querySelector('text');
    if (!text) {
      text = svgNode('text', { class: 'frame-label', 'clip-path': `url(#${viewState[activeView].prefix}-clip-${id})` });
      el.append(text);
    }
    text.setAttribute('pointer-events', 'none');
    text.setAttribute('x', x + 4); text.setAttribute('y', base[id].y + 14);
    renderFrameLabel(frame, text, width, stackLine);
  }
  function placeSubtree(rootID, rootX, rootWidth, target) {
    const stack = [{ id: rootID, x: rootX, width: rootWidth }];
    while (stack.length) {
      const { id, x, width } = stack.pop();
      target.set(id, { x, width });
      const parentWeight = weight(frames[id]);
      let childX = x;
      for (const child of frames[id].children || []) {
        const childWidth = parentWeight ? width * weight(frames[child]) / parentWeight : 0;
        stack.push({ id: child, x: childX, width: childWidth });
        childX += childWidth;
      }
    }
  }
  function layout() {
    invalidateSignatures();
    zoomOut.style.display = zoom === null ? 'none' : '';
    const boxes = new Map();
    files.forEach(file => {
      const total = file.roots.reduce((sum, id) => sum + weight(frames[id]), 0);
      let x = 12;
      for (const root of file.roots) {
        const width = total ? 976 * weight(frames[root]) / total : 0;
        placeSubtree(root, x, width, boxes);
        x += width;
      }
    });
    const ancestors = new Set();
    for (let id = zoom; id !== null && id >= 0; id = frames[id].parent) ancestors.add(id);
    const zoomBoxes = new Map();
    if (zoom !== null) placeSubtree(zoom, 12, 976, zoomBoxes);
    frames.forEach((frame, id) => {
      let geometry = boxes.get(id) || { x: 12, width: 0 };
      let shown = weight(frame) > 0;
      const inZoomFile = zoom !== null && frame.file === frames[zoom].file;
      if (inZoomFile) {
        if (ancestors.has(id)) geometry = { x: 12, width: 976 };
        else if (zoomBoxes.has(id)) geometry = zoomBoxes.get(id);
        else shown = false;
      }
      updateFrame(id, geometry.x, geometry.width, shown, inZoomFile && ancestors.has(id) && id !== zoom);
    });
    overview.querySelectorAll('.file-empty').forEach(el => {
      el.style.display = files[Number(el.dataset.file)].roots.length ? 'none' : 'inline';
    });
    overview.querySelectorAll('.file-empty-filter').forEach(el => {
      const file = files[Number(el.dataset.file)];
      el.textContent = activeView === 'stack' ? 'No call stacks match the filter' : 'No scopes match the filter';
      el.style.display = file.roots.length && !file.roots.some(id => boxes.get(id).width > 0) ? 'inline' : 'none';
    });
  }
  function indexStrings(value, terms) {
    if (typeof value === 'string') terms.push(value.toLowerCase());
    else if (value && typeof value === 'object') {
      for (const item of Object.values(value)) indexStrings(item, terms);
    }
  }
  const searchIndex = new Map();
  function matchesRecord(record) {
    if (!record) return false;
    let terms = searchIndex.get(record);
    if (!terms) {
      terms = [record.toLowerCase()];
      indexStrings(JSON.parse(record), terms);
      searchIndex.set(record, terms);
    }
    return terms.some(term => term.includes(query));
  }
  function sourceText(src) {
    if (!src) return '';
    const parts = [src.func || '', src.file || '', src.line ? String(src.line) : ''];
    for (const caller of src.stack || []) {
      parts.push(caller.func || '', caller.file || '');
    }
    return parts.join(' ').toLowerCase();
  }
  function matches(frame, ref) {
    const file = files[frame.file], scope = file.scopes[ref.scope];
    if (!visible(file, scope)) return false;
    const rawName = frame.name || '(unnamed event)';
    if (`${rawName} ${frame.kind}`.toLowerCase().includes(query) || name(frame).toLowerCase().includes(query)) return true;
    if (ref.event >= 0) {
      const event = scope.events[ref.event];
      if (matchesRecord(event.json)) return true;
      if (sourceText(event.src).includes(query)) return true;
    }
    if (ref.event < 0 && (scope.id.toLowerCase().includes(query) || scope.trace.toLowerCase().includes(query))) return true;
    return (ref.event < 0 || ref.event === scope.root) && matchesRecord(scope.close);
  }
  function frameMatches(id) { return refs(frames[id]).some(ref => matches(frames[id], ref)); }
  function setStatus(summaryText, sourceNode) {
    statusSummary.textContent = summaryText;
    statusSource.replaceChildren();
    if (sourceNode) statusSource.append(sourceNode);
  }
  const dirName = file => {
    const index = file.lastIndexOf('/');
    return index < 0 ? '' : file.slice(0, index + 1);
  };
  const baseName = file => {
    const index = file.lastIndexOf('/');
    return index < 0 ? file : file.slice(index + 1);
  };
  function span(className, value) {
    const el = document.createElementNS(html, 'span');
    el.className = className;
    el.textContent = value;
    return el;
  }
  // One file[:line] slot: directory muted, file name and line highlighted.
  function fileNode(file, line, boldFile) {
    const wrap = document.createElementNS(html, 'span');
    const dir = dirName(file), name = baseName(file);
    if (dir) wrap.append(span('source-dir', dir));
    wrap.append(span(boldFile ? 'source-name' : 'source-file', name));
    if (line > 0) wrap.append(span('source-line-no', `:${line}`));
    return wrap;
  }
  function shortFile(file, line) {
    if (!file) return '';
    return `${baseName(file)}${line > 0 ? `:${line}` : ''}`;
  }
  function sourceSummary(src) {
    if (!src) return '';
    const parts = [];
    const file = shortFile(src.file, src.line || 0);
    if (file) parts.push(file);
    if (src.func) parts.push(src.func);
    return parts.join(' ');
  }
  function sourceCard(signatures, unannotated, files) {
    const card = document.createElementNS(html, 'span');
    const list = signatures || [];
    if (list.length === 1) {
      const entry = list[0];
      card.append(document.createTextNode(entry.func));
      if (entry.file) {
        card.append(span('source-sep', ' · '));
        card.append(fileNode(entry.file, entry.line || 0, true));
      }
      if (unannotated > 0) {
        card.append(span('source-sep', ' · '));
        card.append(span('source-count', `unannotated ×${unannotated}`));
      }
    } else if (list.length > 1) {
      list.slice(0, 3).forEach((entry, index) => {
        if (index > 0) card.append(span('source-sep', ' · '));
        card.append(document.createTextNode(entry.func));
        if (entry.file) {
          card.append(span('source-sep', ' '));
          card.append(fileNode(entry.file, entry.line || 0, false));
        }
        card.append(span('source-count', ` ×${entry.count}`));
      });
      if (unannotated > 0) {
        card.append(span('source-sep', ' · '));
        card.append(span('source-count', `unannotated ×${unannotated}`));
      }
    } else if (files && files.length === 1) {
      card.append(fileNode(files[0].file, files[0].line || 0, true));
    } else if (files && files.length > 1) {
      files.slice(0, 3).forEach((entry, index) => {
        if (index > 0) card.append(span('source-sep', ' · '));
        card.append(fileNode(entry.file, entry.line || 0, false));
        card.append(span('source-count', ` ×${entry.count}`));
      });
    }
    // A frame with no source information at all keeps the slot blank instead of
    // naming a count that carries no location.
    return card.childNodes.length ? card : null;
  }
  // File-only distribution: Go aggregates it for the whole frame; it is only
  // rebuilt here when a Verdict / Rule / Hide PASS filter hides some refs.
  function frameFiles(frame) {
    const visibleRefs = refs(frame);
    if (visibleRefs.length === (frame.refs || []).length) return frame.files || [];
    const groups = new Map();
    for (const ref of visibleRefs) {
      if (ref.event < 0) continue;
      const src = refEvent(frame, ref).src;
      if (!src || !src.file || src.func) continue;
      let entry = groups.get(src.file);
      if (!entry) { entry = { file: src.file, line: 0, count: 0, mixed: false }; groups.set(src.file, entry); }
      entry.count++;
      if (src.line > 0) {
        if (entry.line === 0 && !entry.mixed) entry.line = src.line;
        else if (entry.line !== src.line) { entry.line = 0; entry.mixed = true; }
      } else { entry.line = 0; entry.mixed = true; }
    }
    return [...groups.values()].sort((a, b) => b.count - a.count || (a.file < b.file ? -1 : a.file > b.file ? 1 : 0));
  }
  function updateMessage() {
    if (!query) { message = 'Click a frame to inspect'; }
    else {
      const matched = new Set();
      frames.forEach(frame => refs(frame).forEach(ref => { if (matches(frame, ref)) matched.add(`${frame.file}:${ref.scope}`); }));
      message = `${matched.size} matching scopes`;
    }
    setStatus(message, null);
  }
  function summary(id) {
    const frame = frames[id], file = files[frame.file], visibleRefs = refs(frame);
    const scopeIDs = new Set(visibleRefs.map(ref => ref.scope));
    const scopes = [...scopeIDs].map(index => file.scopes[index]);
    const events = visibleRefs.filter(ref => ref.event >= 0);
    const count = flag => events.filter(ref => file.scopes[ref.scope].events[ref.event].flags & flag).length;
    const countVerdict = verdict => scopes.filter(scope => (scope.verdict || 'unrated') === verdict).length;
    const total = isCodeFrame(frame) ? file.roots.reduce((sum, id) => sum + weight(frames[id]), 0) : file.scopes.filter(scope => visible(file, scope)).length;
    const matched = query ? new Set(visibleRefs.filter(ref => matches(frame, ref)).map(ref => ref.scope)).size : 0;
    const share = fmtNum(weight(frame)), self = fmtNum(visibleRefs.reduce((sum, ref) => sum + ref.self, 0));
    return `${name(frame)} ${frame.kind} · weight ${share} · ${total ? (100 * weight(frame) / total).toFixed(2) : '0'}% · self ${self} · ${scopeIDs.size} scopes · ${events.length} events · event errors ${count(2)} · close errors ${scopes.filter(scope => scope.closeError).length} · incomplete ${scopes.filter(scope => scope.incomplete).length} · ${countVerdict('FAIL')} FAIL/${countVerdict('INSUF')} INSUF/${countVerdict('PASS')} PASS/${countVerdict('unrated')} unrated · violations ${count(4)}${elements[id].dataset.unresolved ? ' · unresolved' : ''}${query ? ` · matched ${matched}/${scopeIDs.size} scopes` : ''}`;
  }
  function pretty(input) {
    let output = '', depth = 0, quoted = false, escaped = false;
    for (let i = 0; i < input.length; i++) {
      const c = input[i];
      if (quoted) { output += c; if (escaped) escaped = false; else if (c === '\\') escaped = true; else if (c === '"') quoted = false; continue; }
      if (c === '"') { quoted = true; output += c; }
      else if (c === '{' || c === '[') { output += c; depth++; if (input[i + 1] !== '}' && input[i + 1] !== ']') output += '\n' + '  '.repeat(depth); }
      else if (c === '}' || c === ']') { depth--; if (input[i - 1] !== '{' && input[i - 1] !== '[') output += '\n' + '  '.repeat(depth); output += c; }
      else if (c === ',') output += ',\n' + '  '.repeat(depth);
      else if (c === ':') output += ': ';
      else output += c;
    }
    return output;
  }
  function button(label, action) {
    const el = document.createElementNS(html, 'button'); el.type = 'button'; el.textContent = label;
    el.className = 'drawer-button';
    el.addEventListener('click', action); return el;
  }
  function copy() { if (raw) navigator.clipboard?.writeText(pretty(raw)); }
  function record(scope, index) {
    if (index >= 0) return scope.events[index] || null;
    if (scope.close) return { json: scope.close };
    if (scope.root >= 0) return scope.events[scope.root] || null;
    return null;
  }
  function stackRow(index, frame) {
    const row = document.createElementNS(html, 'div');
    row.className = 'call-stack-row';
    row.append(span('call-stack-index', `#${index}`));
    const func = frame?.func || '';
    const file = frame?.file || '';
    const line = frame?.line > 0 ? frame.line : 0;
    const loc = file ? (line > 0 ? `${file}:${line}` : file) : (line > 0 ? `line ${line}` : '');
    if (!func && !loc) {
      row.append(document.createTextNode(' '), span('call-stack-unknown', 'Unknown location'));
      return row;
    }
    if (func) row.append(document.createTextNode(' '), span('call-stack-func', func));
    if (loc) row.append(document.createTextNode(' '), span('call-stack-loc', loc));
    return row;
  }
  function stackSection(src) {
    const callers = src?.stack || [];
    if (!callers.length && !src?.stack_truncated) return null;
    const section = document.createElementNS(html, 'div');
    section.className = 'call-stack';
    const heading = document.createElementNS(html, 'div');
    heading.className = 'call-stack-title';
    heading.textContent = 'Call Stack';
    section.append(heading);
    const list = document.createElementNS(html, 'div');
    list.className = 'call-stack-list';
    list.append(stackRow(0, src));
    callers.forEach((caller, i) => list.append(stackRow(i + 1, caller)));
    section.append(list);
    if (src.stack_truncated) {
      const truncated = document.createElementNS(html, 'div');
      truncated.className = 'call-stack-truncated';
      truncated.textContent = 'Stack truncated';
      section.append(truncated);
    }
    return section;
  }
  function showRecord(entry) {
    raw = entry?.json || '';
    const stackEl = stackSection(entry?.src);
    if (timeline) {
      const stackHost = box.querySelector('#timeline-stack');
      if (stackHost) stackHost.replaceChildren(...(stackEl ? [stackEl] : []));
      const pre = box.querySelector('#timeline-json');
      if (pre) pre.textContent = raw ? pretty(raw) : 'No record to inspect';
      return;
    }
    box.replaceChildren();
    if (stackEl) box.append(stackEl);
    const pre = document.createElementNS(html, 'pre'); pre.style.cssText = 'white-space:pre-wrap;overflow-wrap:anywhere'; pre.textContent = raw ? pretty(raw) : 'No record to inspect';
    box.append(pre, button('Copy JSON', copy), button('Back to occurrences', () => { raw = ''; showPage(); }));
  }
  function pagination(count, render) {
    const previous = button('Previous', () => { page--; render(); }); previous.disabled = page === 0;
    const next = button('Next', () => { page++; render(); }); next.disabled = (page + 1) * 25 >= count;
    box.append(previous, document.createTextNode(` Page ${page + 1} · ${count} occurrences `), next);
  }
  function showPage() {
    raw = ''; box.replaceChildren();
    if (!rows.length) { box.textContent = 'No scopes match the filter'; return; }
    pagination(rows.length, showPage);
    const frame = frames[selected], code = isCodeFrame(frame);
    for (const { ref, scope } of rows.slice(page * 25, page * 25 + 25)) {
      const event = ref.event >= 0 ? JSON.parse(scope.events[ref.event].json) : null;
      const root = scope.root >= 0 ? JSON.parse(scope.events[scope.root].json) : null;
      const src = ref.event >= 0 ? scope.events[ref.event].src : null;
      const test = typeof root?.data?.test === 'string' ? ` · ${root.data.test}` : '';
      const origin = code ? stackLabel(frame, ref.line) : sourceSummary(src);
      const row = document.createElementNS(html, 'div');
      if (code) row.style.overflowWrap = 'anywhere';
      row.textContent = `${scope.id} · ${scope.trace}${test}${event ? ` · ${event.id}` : ''}${origin ? ` · ${origin}` : ''}${query && matches(frame, ref) ? ' · match' : ''} `;
      row.append(button('Inspect', () => showRecord(record(scope, ref.event))), button('Open scope', e => openTimeline(scope, ref.event, '', e.currentTarget)));
      box.append(row);
    }
  }
  function showDrawer() { drawer.setAttribute('visibility', 'visible'); resize(); }
  function closeDrawer() { if (timeline) leaveTimeline(); drawer.setAttribute('visibility', 'hidden'); raw = ''; selected = null; picker = null; layout(); resize(); }
  function resize() {
    const contentBottom = timeline ? timeline.bottom : currentFooterBottom;
    const open = drawer.getAttribute('visibility') !== 'hidden';
    const drawerTop = Math.max(Number(svg.dataset.overviewTop || 104), contentBottom + 20);
    if (open) drawer.setAttribute('transform', `translate(0 ${drawerTop})`);
    const height = open ? drawerTop + Number(drawer.dataset.height) : currentOverviewHeight;
    svg.setAttribute('height', height); svg.setAttribute('viewBox', `0 0 1000 ${height}`);
    const background = svg.querySelector('.background'); if (background) background.setAttribute('height', height);
  }
  function showFrameStatus(id) {
    const frame = frames[id];
    if (isCodeFrame(frame)) {
      const visibleRefs = refs(frame);
      const lines = new Set(), events = new Set();
      for (const ref of visibleRefs) {
        lines.add(ref.line || '');
        if (!ref.caller) events.add(refEvent(frame, ref).name || '(unnamed event)');
      }
      const locations = [...lines].map(line => stackLabel(frame, line));
      const emitters = [...events];
      const details = locations.join(', ') + (emitters.length ? ' · Emits ' + emitters.join(', ') : '');
      elements[id].querySelector('title').textContent = details;
      setStatus(summary(id), span('', details));
      return;
    }
    const aggregate = frameSignatures(frame);
    setStatus(summary(id), sourceCard(aggregate.signatures, aggregate.unannotated, frameFiles(frame)));
  }
  function relabel() {
    frames.forEach((frame, id) => {
      if (isCodeFrame(frame)) return;
      const el = elements[id];
      if (!el) return;
      const text = el.querySelector('text');
      const stored = geometry[id];
      if (text && stored && el.style.display !== 'none') renderFrameLabel(frame, text, stored.width);
    });
  }
  function cycleLabelMode() {
    labelMode = labelMode === 'Event' ? 'Signature' : 'Event';
    if (labelControl) labelControl.textContent = `Label: ${labelMode}`;
    if (timeline) timelineLabels.forEach(update => update()); else relabel();
  }
  function openFrame(id, source) {
    leaveTimeline(); picker = null; raw = ''; selected = id; zoom = id; page = 0; trigger = source || elements[id];
    const frame = frames[id], file = files[frame.file];
    rows = refs(frame).map(ref => ({ ref, scope: file.scopes[ref.scope] })).sort((a, b) => a.ref.scope - b.ref.scope || a.ref.event - b.ref.event);
    title.textContent = fit(summary(id), 860); title.setAttribute('aria-label', summary(id));
    showPage(); showDrawer(); layout(); showFrameStatus(id);
  }
  function leaveTimeline() {
    if (timelineGroup) timelineGroup.remove(); timelineGroup = null; timeline = null; raw = '';
    overview.style.display = ''; footer.style.display = '';
  }
  function svgNode(tag, attrs = {}) { const el = document.createElementNS(ns, tag); for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value); return el; }
  // Timeline frames are single events, so the status line shows that event and
  // its merged (native or anchor backfilled) source instead of a frame summary.
  function showEventStatus(event, label, record) {
    const src = event.src || {};
    const entry = { func: src.func || '', file: src.file || '', line: src.line || 0, count: 1 };
    const card = entry.func ? sourceCard([entry], 0, []) : entry.file ? sourceCard([], 0, [entry]) : null;
    setStatus(`${label} ${record.kind || ''}${event.seq ? ` · seq ${event.seq}` : ''}`.trim(), card);
  }
  function timelineLabel(event, data) {
    const prefix = event.seq ? `${event.seq} ` : '';
    const name = data.name || '(unnamed event)';
    const func = event.src && event.src.func;
    if (labelMode === 'Signature' && func) return prefix + func;
    return prefix + name;
  }
  function timelineRootLabel(event, data, scope) {
    const func = event.src && event.src.func;
    if (labelMode === 'Signature' && func) return func;
    return `${data.name || '(unnamed event)'} · ${data.kind || 'scope'} · ${scope.id}`;
  }
  function drawTimeline(scope, selectedRule) {
    if (timeline) timeline.rule = selectedRule;
    if (timelineGroup) timelineGroup.remove();
    const group = svgNode('g', { id: 'timeline-view', 'font-family': 'ui-monospace,monospace', 'font-size': '11' });
    svg.insertBefore(group, footer);
    const links = scope.links || [], captions = links.filter(link => link.rule && link.rule === selectedRule && link.caption);
    const rootY = Number(svg.dataset.overviewTop || 104), eventTop = rootY + 22 + (links.some(link => link.rule) ? Math.max(24, captions.length * 16 + 8) : 0);
    const allNonRoot = (scope.events || []).map((event, index) => ({ event, index })).filter(item => item.index !== scope.root);
    const events = proofOnly ? allNonRoot.filter(item => Boolean(item.event.flags & 8)) : allNonRoot;
    const ghostSlots = scope.incomplete ? 1 : 0, slotWidth = 976 / Math.max(1, allNonRoot.length + ghostSlots), points = new Map();
    let bottom = rootY + 20;
    timelineLabels = [];
    function frame(event, index, x, y, width, labelOf) {
      let label = labelOf();
      const record = JSON.parse(event.json), node = svgNode('g', { class: 'flame-frame timeline-frame', tabindex: '0', role: 'button', 'data-event-index': index, 'aria-label': `${label} ${record.kind || ''}` });
      if (event.flags & 1) node.setAttribute('data-unresolved', 'true');
      node.append(svgNode('rect', { x, y, width, height: 20 }));
      node.style.setProperty('--seed', nameSeed(record.name || '(unnamed event)'));
      node.style.setProperty('--depth', Math.min(event.slot ? event.slot[2] + 1 : 0, 6));
      node.classList.toggle('plain', timeline.plain);
      colorFrame(node, scope.verdict, 1, Boolean(event.flags & 4));
      node.classList.toggle('incomplete', scope.incomplete);
      const text = svgNode('text', { class: 'frame-label', x: x + 4, y: y + 14 });
      node.append(text); group.append(node); fitLabel(text, label, width);
      const tip = svgNode('title'); tip.textContent = label; node.append(tip);
      timelineLabels.push(() => {
        label = labelOf();
        fitLabel(text, label, width); tip.textContent = label;
        node.setAttribute('aria-label', `${label} ${record.kind || ''}`);
      });
      node.addEventListener('mouseenter', () => { showEventStatus(event, label, record); });
      node.addEventListener('focus', () => { showEventStatus(event, label, record); });
      node.addEventListener('mouseleave', () => { setStatus(message, null); });
      node.addEventListener('blur', () => { setStatus(message, null); });
      activate(node, () => showRecord(event)); points.set(index, { x: x + width / 2, y: y + 10 }); bottom = Math.max(bottom, y + 20);
    }
    if (scope.root >= 0) { const event = scope.events[scope.root], data = JSON.parse(event.json); frame(event, scope.root, 12, rootY, 976, () => timelineRootLabel(event, data, scope)); }
    events.forEach(({ event, index }) => { const slot = event.slot || [0, 0, 0], data = JSON.parse(event.json); frame(event, index, 12 + slot[0] * slotWidth, eventTop + slot[2] * 22, (slot[1] - slot[0] + 1) * slotWidth, () => timelineLabel(event, data)); });
    if (ghostSlots) { group.append(svgNode('rect', { class: 'timeline-ghost', x: 12 + events.length * slotWidth, y: eventTop, width: slotWidth, height: 20, fill: '#FFF1C2', stroke: '#BF8700', 'stroke-dasharray': '4 2' })); bottom = Math.max(bottom, eventTop + 20); }
    links.forEach(link => {
      if (link.rule && link.rule !== selectedRule) return;
      const from = points.get(link.from), to = points.get(link.to); if (!from || !to) return;
      let cx = (from.x + to.x) / 2; if (from.x === to.x) cx = Math.max(12, Math.min(988, cx + (cx < 500 ? 64 : -64)));
      const cy = Math.max(rootY + 20, Math.min(from.y, to.y) - 14);
      const kindClass = link.rule ? (link.status === 'FAIL' ? 'status-fail' : link.status === 'INSUF' ? 'status-insuf' : 'status-pass') : 'async';
      const path = svgNode('path', { class: `timeline-link ${kindClass}`, d: `M ${from.x} ${from.y} Q ${cx} ${cy} ${to.x} ${to.y}`, 'marker-end': 'url(#rule-arrow)' });
      group.append(path);
      if (link.rule && link.caption) {
        const text = svgNode('text', { class: `timeline-caption ${kindClass}`, x: 16, y: rootY + 36 + captions.indexOf(link) * 16 });
        group.append(text); fitLabel(text, link.caption, 968);
        const tip = svgNode('title'); tip.textContent = link.caption; text.append(tip);
      }
    });
    timelineGroup = group; timeline.bottom = bottom; resize();
  }
  function showPicker() {
    raw = ''; box.replaceChildren(); title.textContent = fit(`${picker.rule} · ${picker.scopes.length} eligible scopes`, 860);
    pagination(picker.scopes.length, showPicker);
    picker.scopes.slice(page * 25, page * 25 + 25).forEach(scope => box.append(button(`Open scope ${scope.id}`, e => openTimeline(scope, -1, picker.rule, e.currentTarget))));
  }
  function openTimeline(scope, index = -1, rule = '', source = null) {
    const returnFocus = source || document.activeElement;
    const returnIndex = returnFocus?.parentNode ? [...box.querySelectorAll('button')].indexOf(returnFocus) : -1;
    const plain = selected !== null && elements[selected].classList.contains('plain');
    leaveTimeline(); timeline = { scope, plain, bottom: 70, returnFocus, returnIndex };
    overview.style.display = 'none'; footer.style.display = 'none';
    title.textContent = fit(`Scope ${scope.id} · ${scope.verdict || 'unrated'}`, 860);
    const back = button('Back to graph', () => {
      const focus = timeline.returnFocus, returnIndex = timeline.returnIndex; leaveTimeline();
      if (picker) { showPicker(); showDrawer(); } else if (selected !== null) { title.textContent = fit(summary(selected), 860); showPage(); showDrawer(); } else closeDrawer();
      layout(); resize();
      const replacement = returnIndex >= 0 ? box.querySelectorAll('button')[returnIndex] : null;
      if (focus?.isConnected) focus.focus(); else if (replacement) replacement.focus(); else if (trigger?.isConnected) trigger.focus();
    });
    box.replaceChildren(back);
    const selector = document.createElementNS(html, 'select'); selector.className = 'control-select'; selector.setAttribute('aria-label', 'Rule overlay');
    function option(label, value) { const el = document.createElementNS(html, 'option'); el.value = value; el.textContent = label; selector.append(el); }
    option('No rule overlay', ''); [...new Set((scope.links || []).filter(link => link.rule).map(link => link.rule))].forEach(id => option(id, id));
    selector.value = rule; selector.addEventListener('change', () => drawTimeline(scope, selector.value)); box.append(selector);
    if (scope.root >= 0) box.append(button('Scope root', () => showRecord(scope.events[scope.root])));
    if (scope.close) box.append(button('Close record', () => showRecord({ json: scope.close }))); else box.append(document.createTextNode(' No close record '));
    if (scope.ghost) { const ghost = document.createElementNS(html, 'div'); ghost.textContent = scope.ghost; box.append(ghost); }
    const stack = document.createElementNS(html, 'div'); stack.id = 'timeline-stack';
    const pre = document.createElementNS(html, 'pre'); pre.id = 'timeline-json'; pre.style.cssText = 'white-space:pre-wrap;overflow-wrap:anywhere'; box.append(stack, pre, button('Copy JSON', copy));
    showRecord(record(scope, index)); drawTimeline(scope, rule); showDrawer(); setStatus(`Scope ${scope.id} timeline`, null);
    back.focus();
  }
  function reset() {
    const focus = trigger; leaveTimeline(); zoom = null; query = ''; closeDrawer();
    verdict = ''; ruleFilter = ''; hidePass = false; proofOnly = false;
    if (ruleFilterControl) ruleFilterControl.value = '';
    syncFilterControls();
    layout(); updateMessage(); resize();
    if (focus?.isConnected && focus.getAttribute('visibility') !== 'hidden' && focus.style.display !== 'none') focus.focus(); else document.getElementById('reset').focus();
  }
  function control(text, x, action) {
    const el = svgNode('text', { class: 'control', tabindex: '0', role: 'button', x, y: 22 }); el.textContent = text; document.getElementById('controls').append(el); activate(el, action); return el;
  }
  const zoomOut = control('Zoom out', 694, () => {
    const previous = zoom;
    zoom = null;
    closeDrawer(); updateMessage();
    elements[previous]?.focus();
  });
  function bindFrame(el, id) {
    activate(el, () => openFrame(id, el));
    el.addEventListener('mouseenter', () => { showFrameStatus(id); });
    el.addEventListener('focus', () => { showFrameStatus(id); });
    el.addEventListener('mouseleave', () => { setStatus(message, null); });
    el.addEventListener('blur', () => { setStatus(message, null); });
  }
  elements.forEach((el, id) => { if (el) bindFrame(el, id); });
  function ensureViewDOM(viewName) {
    const state = viewState[viewName];
    if (state.built) return;
    const depths = new Array(state.frames.length).fill(0);
    files.forEach((_, fi) => {
      const stack = state.roots[fi].map(id => ({ id, depth: 0 }));
      while (stack.length) {
        const { id, depth } = stack.pop();
        depths[id] = depth;
        for (const child of state.frames[id].children || []) stack.push({ id: child, depth: depth + 1 });
      }
    });
    const groups = new Map();
    for (const g of overview.querySelectorAll('.file-group[data-file]')) groups.set(Number(g.dataset.file), g);
    state.frames.forEach((frame, id) => {
      const file = files[frame.file];
      const plain = !file.report && !file.scopes.some(s => s.verdict);
      let cls = 'flame-frame status-unrated';
      if (frame.ordinal > 1) cls += ' repeat';
      if (plain) cls += ' plain';
      const attrs = {
        class: cls,
        'data-frame': id,
        'data-file': frame.file,
        style: `--seed:${nameSeed(frame.name || '')};--ratio:0;--depth:${Math.min(depths[id], 6)}`,
        tabindex: '0',
        role: 'button',
      };
      if (frame.unresolved) attrs['data-unresolved'] = 'true';
      const el = svgNode('g', attrs);
      const rect = svgNode('rect', { id: `${state.prefix}-box-${id}`, x: 12, y: 0, width: 0, height: 20, rx: 1, stroke: '#ffffff', 'stroke-width': 1 });
      const clip = svgNode('clipPath', { id: `${state.prefix}-clip-${id}` });
      clip.append(svgNode('use', { href: `#${state.prefix}-box-${id}` }));
      const text = svgNode('text', { class: 'frame-label', 'clip-path': `url(#${state.prefix}-clip-${id})`, 'pointer-events': 'none' });
      const titleEl = svgNode('title');
      const totalW = (frame.refs || []).reduce((s, r) => s + r.weight, 0);
      const totalSelf = (frame.refs || []).reduce((s, r) => s + r.self, 0);
      const scopeCount = new Set((frame.refs || []).map(r => r.scope)).size;
      titleEl.textContent = `${name(frame)} · weight ${fmtNum(totalW)} · self ${fmtNum(totalSelf)} · ${scopeCount} scopes · ${(frame.refs || []).length} events`;
      el.append(rect, clip, text, titleEl);
      groups.get(frame.file)?.append(el);
      bindFrame(el, id);
      state.elements[id] = el;
      state.base[id] = { y: 0 };
    });
    state.built = true;
  }
  function repositionFiles() {
    const top = Number(svg.dataset.overviewTop || 104);
    let y = top;
    files.forEach((file, fi) => {
      const group = overview.querySelector(`.file-group[data-file="${fi}"]`);
      const fileTop = y;
      const header = group?.querySelector('.file-header');
      if (header) header.setAttribute('y', fileTop + 13);
      if (!file.roots.length) {
        const empty = group?.querySelector('.file-empty');
        if (empty) empty.setAttribute('y', fileTop + 35);
        y = fileTop + 44 + 16;
        return;
      }
      const forestTop = fileTop + 22;
      const emptyFilter = group?.querySelector('.file-empty-filter');
      if (emptyFilter) emptyFilter.setAttribute('y', forestTop + 14);
      let maxDepth = 0;
      const stack = file.roots.map(id => ({ id, depth: 0 }));
      while (stack.length) {
        const { id, depth } = stack.pop();
        const fy = forestTop + depth * 22;
        base[id].y = fy;
        elements[id]?.querySelector('rect')?.setAttribute('y', fy);
        if (depth > maxDepth) maxDepth = depth;
        for (const child of frames[id].children || []) stack.push({ id: child, depth: depth + 1 });
      }
      y = forestTop + (maxDepth + 1) * 22 + 20;
    });
    const newFooterTop = y;
    footer.setAttribute('transform', newFooterTop === origFooterTop ? '' : `translate(0 ${newFooterTop - origFooterTop})`);
    currentFooterBottom = newFooterTop + footerHeight;
    currentOverviewHeight = Math.max(currentFooterBottom + 8, top + 40);
  }
  function switchView(nextView) {
    if (nextView === activeView) return;
    leaveTimeline(); zoom = null; selected = null; picker = null; raw = ''; closeDrawer();
    for (const el of viewState[activeView].elements) if (el) el.style.display = 'none';
    activeView = nextView;
    const state = viewState[activeView];
    ensureViewDOM(activeView);
    frames = state.frames;
    elements = state.elements;
    base = state.base;
    geometry = [];
    files.forEach((f, fi) => { f.roots = state.roots[fi]; });
    if (viewControl) {
      viewControl.textContent = activeView === 'stack' ? 'View: Stack' : 'View: Events';
      viewControl.setAttribute('aria-pressed', String(activeView === 'stack'));
    }
    repositionFiles();
    layout(); updateMessage(); resize();
  }
  activate(document.getElementById('search'), () => {
    const value = window.prompt('Search frames and evidence', query); if (value === null) return;
    const next = value.toLowerCase(); if (next !== query) { query = next; leaveTimeline(); zoom = null; closeDrawer(); }
    layout(); updateMessage(); resize();
  });
  activate(document.getElementById('reset'), reset);
  activate(document.getElementById('theme'), () => svg.classList.toggle('dark'));
  if (viewControl) activate(viewControl, () => switchView(activeView === 'events' ? 'stack' : 'events'));
  if (labelControl) activate(labelControl, cycleLabelMode);
  activate(document.getElementById('drawer-close'), closeDrawer);
  function syncFilterControls() {
    if (!filterControl) return;
    filterControl.value = verdict;
    hideControl.textContent = hidePass ? 'Show PASS' : 'Hide PASS';
    hideControl.setAttribute('aria-pressed', String(hidePass));
    if (proofControl) {
      proofControl.textContent = proofOnly ? 'All events' : 'Proof only';
      proofControl.setAttribute('aria-pressed', String(proofOnly));
    }
  }
  if (files.some(file => file.report)) {
    const host = svgNode('foreignObject', { x: 232, y: 3, width: 168, height: 28 });
    ruleFilterControl = document.createElementNS(html, 'select');
    ruleFilterControl.className = 'control-select';
    ruleFilterControl.setAttribute('aria-label', 'Rule');
    const rules = new Map();
    for (const file of files) for (const result of file.report?.rules || []) rules.set(result.id, result.kind);
    for (const [value, label] of [['', 'All rules'], ...rules]) {
      const option = document.createElementNS(html, 'option');
      option.value = value; option.textContent = label === 'invariant' ? `${value} (invariant)` : value;
      ruleFilterControl.append(option);
    }
    host.append(ruleFilterControl); document.getElementById('controls').append(host);
    const verdictHost = svgNode('foreignObject', { x: 408, y: 3, width: 110, height: 28 });
    filterControl = document.createElementNS(html, 'select');
    filterControl.className = 'control-select';
    filterControl.setAttribute('aria-label', 'Scope verdict');
    for (const value of ['', 'FAIL', 'INSUF', 'PASS', 'Unrated']) {
      const option = document.createElementNS(html, 'option');
      option.value = value; option.textContent = value || 'All scopes'; filterControl.append(option);
    }
    verdictHost.append(filterControl); document.getElementById('controls').append(verdictHost);
    function changed() { leaveTimeline(); zoom = null; closeDrawer(); layout(); updateMessage(); syncFilterControls(); }
    ruleFilterControl.addEventListener('change', () => { ruleFilter = ruleFilterControl.value; if (ruleFilter && !verdict) verdict = 'PASS'; changed(); });
    filterControl.addEventListener('change', () => { verdict = filterControl.value; hidePass = false; changed(); });
    hideControl = control('Hide PASS', 528, () => { hidePass = !hidePass; ruleFilter = ''; verdict = ''; ruleFilterControl.value = ''; changed(); });
    proofControl = control('Proof only', 612, () => { proofOnly = !proofOnly; changed(); });
    syncFilterControls();
  }
  document.querySelectorAll('.rule-filter').forEach(el => activate(el, () => {
    const file = files[Number(el.dataset.file)], rule = el.dataset.rule;
    const scopes = file.scopes.filter(scope => visible(file, scope) && (scope.links || []).some(link => link.rule === rule));
    leaveTimeline(); zoom = null; closeDrawer(); layout(); trigger = el;
    if (!scopes.length) { message = 'No unambiguous event relationships available'; setStatus(message, null); return; }
    picker = { rule, scopes }; page = 0; showPicker(); showDrawer(); message = `${scopes.length} eligible scopes for ${rule}`; setStatus(message, null);
  }));
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape') { e.preventDefault(); reset(); }
    else if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey && !/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName)) { e.preventDefault(); document.getElementById('search').dispatchEvent(new MouseEvent('click')); }
    else if (e.key.toLowerCase() === 'c' && !e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && raw && !/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName)) copy();
  });
  layout();

  // Test seam. The file is embedded verbatim by //go:embed and runs as a
  // browser IIFE, so this export is inert there: `module` is undefined in a
  // browser. node:test imports the same file and drives these functions
  // directly, which is the only way to cover them without testing a copy.
  if (typeof module !== 'undefined') {
    module.exports = {
      visible, isCodeFrame, name, nameSeed, fit, signatureText, stackLabelParts, stackLabel,
      commonStackLine, indexStrings, sourceText, baseName, shortFile, sourceSummary, pretty, record,
      fitLabel, truncatePart, applyFrameLabel,
    };
  }
})();
