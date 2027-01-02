(function () {
  "use strict";

  const state = {
    nodes: [],
    relations: [],
    tables: [],
    selectedTables: new Set(),
    startIds: [],
    endIds: [],
    selectedNode: null,
    selectedRel: null,
    lastQueryResult: null,
  };

  let canvas = null;

  function $(id) {
    return document.getElementById(id);
  }

  function showToast(msg, isError = false) {
    const el = $("toast");
    el.textContent = msg;
    el.style.borderColor = isError ? "#ef4444" : "#6366f1";
    el.classList.add("show");
    clearTimeout(showToast._timer);
    showToast._timer = setTimeout(() => el.classList.remove("show"), 2600);
  }

  async function api(path, method = "GET", body = null) {
    const opts = {
      method,
      headers: { "Content-Type": "application/json" },
    };
    if (body !== null) {
      opts.body = JSON.stringify(body);
    }
    const resp = await fetch(path, opts);
    const text = await resp.text();
    let data = {};
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (_) {
        throw new Error(`HTTP ${resp.status}: ${text.slice(0, 160)}`);
      }
    }
    if (!resp.ok || (data.status_code && data.status_code !== 200)) {
      throw new Error(data.status_msg || data.message || `HTTP ${resp.status}`);
    }
    return data;
  }

  function parsePropertiesJSON(raw) {
    const trimmed = (raw || "").trim();
    if (!trimmed) return {};
    const parsed = JSON.parse(trimmed);
    if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new Error("属性必须是 JSON 对象（例如 {\"comment\":\"说明\"}）");
    }
    const out = {};
    for (const [k, v] of Object.entries(parsed)) {
      out[k] = v === null || v === undefined ? "" : String(v);
    }
    return out;
  }

  function nodeFieldName(n) {
    return (n && (n.name || (n.properties && n.properties.name))) || "";
  }

  function nodeDisplay(n) {
    if (!n) return "";
    const name = nodeFieldName(n) || `node_${n.id}`;
    return `${n.label}.${name} (#${n.id})`;
  }

  function findNodeByLabelAndName(label, name) {
    return state.nodes.find((n) => {
      const f = n.name || (n.properties && n.properties.name);
      return n.label === label && f === name;
    });
  }

  async function loadHealth() {
    try {
      const res = await api("/health");
      const a = res.attach || {};
      const modePill = $("pill-mode");
      modePill.textContent = `模式: ${a.mode || "--"}`;
      modePill.className = "pill ok";

      const graphPill = $("pill-graph");
      graphPill.textContent = a.graph_ok ? "图存储: 已连接" : "图存储: 异常";
      graphPill.className = `pill ${a.graph_ok ? "ok" : "warn"}`;

      const rdsPill = $("pill-rds");
      if (a.rds_ok) {
        rdsPill.textContent = `RDS: ${a.rds_db || "ok"}`;
        rdsPill.className = "pill ok";
      } else if (a.rds_optional) {
        rdsPill.textContent = "RDS: 可选(未启用)";
        rdsPill.className = "pill";
      } else {
        rdsPill.textContent = "RDS: 未连接";
        rdsPill.className = "pill warn";
      }
      $("current-db-name").textContent = a.rds_db || "--";
    } catch (err) {
      showToast("健康检查失败: " + err.message, true);
    }
  }

  async function loadGraph(relayout = false) {
    try {
      const res = await api("/graph");
      const g = (res.attach && res.attach.result) || { Nodes: [], Relations: [] };
      state.nodes = g.Nodes || [];
      state.relations = g.Relations || [];

      const nodeById = new Map(state.nodes.map((n) => [n.id, n]));
      const relById = new Map(state.relations.map((r) => [r.id, r]));
      state.startIds = state.startIds.filter((id) => nodeById.has(id));
      state.endIds = state.endIds.filter((id) => nodeById.has(id));
      if (state.lastQueryResult) {
        const resultNodes = state.lastQueryResult.Nodes || [];
        const resultRels = state.lastQueryResult.Relations || [];
        const isStaleNode = (n) => {
          const live = nodeById.get(n.id);
          return (
            !live ||
            live.label !== n.label ||
            nodeFieldName(live) !== nodeFieldName(n) ||
            (live.degree || 1) !== (n.degree || 1)
          );
        };
        const hasMissingResultNode = resultNodes.some(isStaleNode);
        const hasMissingPathNode = (state.lastQueryResult.paths || []).some((p) =>
          (p.nodes || []).some(isStaleNode)
        );
        const hasMissingResultRel = resultRels.some((r) => !relById.has(r.id));
        const hasMissingPathRel = (state.lastQueryResult.paths || []).some((p) =>
          (p.relations || []).some((r) => !relById.has(r.id))
        );
        if (hasMissingResultNode || hasMissingPathNode || hasMissingResultRel || hasMissingPathRel) {
          resetQueryOutput();
        }
      }

      canvas.setData(state.nodes, state.relations, relayout);
      if (relayout) {
        canvas.fitToView();
      }
      refreshNodeSelectors();
      updateStats();
      renderChips();
      syncHighlights();

      if (state.selectedNode) {
        const latestNode = state.nodes.find((n) => n.id === state.selectedNode.id);
        if (latestNode) {
          showNodeInspector(latestNode);
        } else {
          clearInspector();
        }
      } else if (state.selectedRel) {
        const latestRel = state.relations.find((r) => r.id === state.selectedRel.id);
        if (latestRel) {
          showRelationInspector(latestRel);
        } else {
          clearInspector();
        }
      }
    } catch (err) {
      showToast("加载图谱失败: " + err.message, true);
    }
  }

  async function loadRDSTables() {
    const listEl = $("rds-table-list");
    try {
      const res = await api("/getTableMessage");
      const tables = (res.attach && res.attach.result) || [];
      const db = (res.attach && res.attach.database) || "--";
      state.tables = tables;
      const tableSet = new Set(tables);
      for (const t of Array.from(state.selectedTables)) {
        if (!tableSet.has(t)) {
          state.selectedTables.delete(t);
        }
      }
      $("current-db-name").textContent = db;
      renderTableChecklist();
      updateStats();
    } catch (err) {
      listEl.innerHTML = "";
      const hint = document.createElement("div");
      hint.className = "empty-hint";
      hint.textContent = String(err.message || "").includes("rds store is not initialized")
        ? "当前为纯图谱模式（未配置 MySQL 数据源），可通过「DDL 导入」或「节点 & 关系」建模"
        : "获取表失败: " + err.message;
      listEl.appendChild(hint);
    }
  }

  function updateStats() {
    const tableCount = new Set(state.nodes.map((n) => n.label).filter(Boolean)).size;
    $("pill-counts").textContent = `表 ${tableCount} · 节点 ${state.nodes.length} · 关系 ${state.relations.length}`;
  }

  function refreshNodeSelectors() {
    const sorted = [...state.nodes].sort((a, b) => {
      if (a.label !== b.label) return a.label.localeCompare(b.label);
      return a.id - b.id;
    });

    const fillSelect = (el, placeholder) => {
      const prev = el.value;
      el.innerHTML = `<option value="">${placeholder}</option>`;
      for (const n of sorted) {
        const opt = document.createElement("option");
        opt.value = String(n.id);
        opt.textContent = nodeDisplay(n);
        el.appendChild(opt);
      }
      if (prev && Array.from(el.options).some((o) => o.value === prev)) {
        el.value = prev;
      } else {
        el.value = "";
      }
    };

    fillSelect($("select-add-start"), "+ 从下拉选择添加起点字段...");
    fillSelect($("select-add-end"), "+ 从下拉选择添加终点字段...");
    fillSelect($("create-rel-from"), "选择起始字段节点...");
    fillSelect($("create-rel-to"), "选择目标字段节点...");
  }

  function renderChips() {
    const renderList = (container, ids, cls, onRemove) => {
      container.innerHTML = "";
      if (ids.length === 0) {
        container.innerHTML = `<span class="hint-text" style="margin:2px 4px;">点击画布节点或下拉添加</span>`;
        return;
      }
      for (const id of ids) {
        const n = state.nodes.find((x) => x.id === id);
        const span = document.createElement("span");
        span.className = `chip ${cls}`;
        span.textContent = n ? nodeDisplay(n) : `#${id}`;
        const btn = document.createElement("button");
        btn.type = "button";
        btn.textContent = "×";
        btn.onclick = () => onRemove(id);
        span.appendChild(btn);
        container.appendChild(span);
      }
    };

    renderList($("start-chips"), state.startIds, "chip-start", (id) => {
      state.startIds = state.startIds.filter((x) => x !== id);
      if (state.startIds.length === 0) {
        resetQueryOutput();
      }
      syncHighlights();
      renderChips();
    });
    renderList($("end-chips"), state.endIds, "chip-end", (id) => {
      state.endIds = state.endIds.filter((x) => x !== id);
      if (state.endIds.length === 0) {
        resetQueryOutput();
      }
      syncHighlights();
      renderChips();
    });
  }

  function syncHighlights(activePath = null) {
    let pathNodeIds = [];
    let pathRelIds = [];
    if (activePath) {
      pathNodeIds = (activePath.nodes || []).map((n) => n.id);
      pathRelIds = (activePath.relations || []).map((r) => r.id);
    } else if (state.lastQueryResult) {
      pathNodeIds = (state.lastQueryResult.Nodes || []).map((n) => n.id);
      pathRelIds = (state.lastQueryResult.Relations || []).map((r) => r.id);
    }
    canvas.setHighlights({
      startIds: state.startIds,
      endIds: state.endIds,
      pathNodeIds,
      pathRelIds,
    });
  }

  function addStartId(id) {
    if (state.startIds.includes(id)) {
      return false;
    }
    state.startIds.push(id);
    renderChips();
    syncHighlights();
    return true;
  }

  function addEndId(id) {
    if (state.endIds.includes(id)) {
      return false;
    }
    state.endIds.push(id);
    renderChips();
    syncHighlights();
    return true;
  }

  async function runQueryPath() {
    if (state.startIds.length === 0 || state.endIds.length === 0) {
      showToast("请至少选择一个起点字段和一个终点字段", true);
      return;
    }
    const rawMin = $("input-min-hops").value.trim();
    const rawMax = $("input-max-hops").value.trim();
    const min = rawMin === "" ? 1 : parseInt(rawMin, 10);
    const max = rawMax === "" ? 8 : parseInt(rawMax, 10);
    if (isNaN(min) || isNaN(max) || min < 0 || max < 1 || max > 15 || min > max) {
      showToast("跳数范围不合法：需满足 0 ≤ 最小跳数 ≤ 最大跳数 ≤ 15", true);
      return;
    }
    const joinType = $("select-join-type").value;
    const dialect = $("select-dialect").value;

    try {
      const res = await api("/queryPath", "POST", {
        start_node: state.startIds,
        end_node: state.endIds,
        min,
        max,
        is_direct: $("check-is-direct").checked,
        join_type: joinType,
        dialect,
      });
      const result = (res.attach && res.attach.result) || {};
      state.lastQueryResult = result;
      renderQueryResult(result);
      syncHighlights();
      showToast(`查询完成：找到 ${(result.paths || []).length} 条有效路径`);
    } catch (err) {
      showToast("路径查询失败: " + err.message, true);
    }
  }

  function resetQueryOutput() {
    state.lastQueryResult = null;
    $("sql-output").textContent = "-- 选择起点和终点字段后点击查询";
    $("sql-warnings").innerHTML = "";
    $("sql-warnings").style.display = "";
    $("btn-show-combined-sql").style.display = "none";
    $("path-count").textContent = "0";
    const list = $("path-list");
    list.innerHTML = "";
    const hint = document.createElement("div");
    hint.className = "empty-hint";
    hint.textContent = "暂无查询结果";
    list.appendChild(hint);
  }

  function renderQueryResult(result) {
    const sqlObj = result.sql || {};
    $("sql-output").textContent = sqlObj.sql || "-- 未能生成 SQL（当前起点无法满足路径入度要求）";
    $("btn-show-combined-sql").style.display = "none";

    const warnEl = $("sql-warnings");
    warnEl.innerHTML = "";
    warnEl.style.display = "";
    for (const w of sqlObj.warnings || []) {
      const div = document.createElement("div");
      div.textContent = "⚠ " + w;
      warnEl.appendChild(div);
    }

    const paths = result.paths || [];
    $("path-count").textContent = String(paths.length);
    const list = $("path-list");
    list.innerHTML = "";
    if (paths.length === 0) {
      const hint = document.createElement("div");
      hint.className = "empty-hint";
      hint.textContent = "未找到满足 degree 入度约束的路径";
      list.appendChild(hint);
      return;
    }

    paths.forEach((p, idx) => {
      const card = document.createElement("div");
      card.className = "path-card";
      const title = document.createElement("div");
      title.className = "path-card-title";
      title.textContent = `路径 #${idx + 1} (${(p.relations || []).length} 跳)`;
      card.appendChild(title);

      for (const step of p.steps || []) {
        const div = document.createElement("div");
        div.className = "path-step";
        div.textContent = "• " + step;
        card.appendChild(div);
      }
      card.onclick = () => {
        if (card.classList.contains("active")) {
          card.classList.remove("active");
          $("btn-show-combined-sql").style.display = "none";
          $("sql-output").textContent = sqlObj.sql || "-- 未能生成 SQL（当前起点无法满足路径入度要求）";
          $("sql-warnings").style.display = "";
          syncHighlights();
          return;
        }
        document.querySelectorAll(".path-card").forEach((c) => c.classList.remove("active"));
        card.classList.add("active");
        if (p.sql) {
          $("sql-output").textContent = p.sql;
          $("btn-show-combined-sql").style.display = "inline-block";
          $("sql-warnings").style.display = "none";
        } else {
          $("sql-output").textContent = sqlObj.sql || "-- 未能生成 SQL（当前起点无法满足路径入度要求）";
          $("btn-show-combined-sql").style.display = "none";
          $("sql-warnings").style.display = "";
        }
        syncHighlights(p);
      };
      list.appendChild(card);
    });
  }

  function renderTableChecklist() {
    const box = $("rds-table-list");
    box.innerHTML = "";
    if (state.tables.length === 0) {
      box.innerHTML = `<div class="empty-hint">当前库暂无数据表</div>`;
      return;
    }
    for (const tbl of state.tables) {
      const row = document.createElement("div");
      row.className = "table-check-item";

      const left = document.createElement("label");
      left.style.display = "flex";
      left.style.alignItems = "center";
      left.style.gap = "6px";
      left.style.cursor = "pointer";

      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.checked = state.selectedTables.has(tbl);
      cb.onchange = () => {
        if (cb.checked) state.selectedTables.add(tbl);
        else state.selectedTables.delete(tbl);
      };

      const nameBtn = document.createElement("button");
      nameBtn.type = "button";
      nameBtn.className = "table-name-btn";
      nameBtn.textContent = tbl;
      nameBtn.onclick = (e) => {
        e.preventDefault();
        previewTableFields(tbl);
      };

      left.appendChild(cb);
      left.appendChild(nameBtn);
      row.appendChild(left);
      box.appendChild(row);
    }
  }

  async function previewTableFields(tableName) {
    try {
      const res = await api("/getFieldMessage", "POST", [tableName]);
      const fields = ((res.attach && res.attach.result) || {})[tableName] || [];
      const box = $("rds-fields-preview");
      box.innerHTML = "";

      const header = document.createElement("div");
      header.style.fontWeight = "600";
      header.style.marginBottom = "6px";
      header.style.color = "#e2e8f0";
      header.textContent = `${tableName} (${fields.length} 字段)`;
      box.appendChild(header);

      for (const f of fields) {
        const row = document.createElement("div");
        row.className = "field-row";

        const left = document.createElement("span");
        const strong = document.createElement("strong");
        strong.textContent = f.Field || "";
        left.appendChild(strong);
        if (f.Key) {
          left.appendChild(document.createTextNode(" "));
          const em = document.createElement("em");
          em.textContent = `[${f.Key}]`;
          left.appendChild(em);
        }

        const right = document.createElement("span");
        right.style.color = "#94a3b8";
        right.textContent = f.Type || "";

        row.appendChild(left);
        row.appendChild(right);
        box.appendChild(row);
      }
    } catch (err) {
      showToast("获取字段失败: " + err.message, true);
    }
  }

  function showNodeInspector(node) {
    state.selectedNode = node;
    state.selectedRel = null;
    canvas.setSelection(node.id, null);

    $("inspector-empty").style.display = "none";
    $("inspector-rel").style.display = "none";
    $("inspector-node").style.display = "block";

    $("insp-node-badge").textContent = `节点 #${node.id} · ${node.label}`;
    $("impact-summary-box").style.display = "none";
    $("impact-summary-box").textContent = "";
    $("edit-node-id").value = String(node.id);
    $("edit-node-label").value = node.label || "";
    $("edit-node-name").value = node.name || (node.properties && node.properties.name) || "";
    $("edit-node-degree").value = String(node.degree || (node.properties && node.properties.degree) || 1);
    $("edit-node-unique").checked = !!node.unique;
    $("edit-node-props").value = JSON.stringify(node.properties || {}, null, 2);
  }

  function showRelationInspector(rel) {
    state.selectedRel = rel;
    state.selectedNode = null;
    canvas.setSelection(null, rel.id);

    $("inspector-empty").style.display = "none";
    $("inspector-node").style.display = "none";
    $("inspector-rel").style.display = "block";

    const fromNode = state.nodes.find((n) => n.id === (rel.from_node && rel.from_node.id));
    const toNode = state.nodes.find((n) => n.id === (rel.to_node && rel.to_node.id));
    $("insp-rel-badge").textContent = `关系 #${rel.id} · ${rel.type}`;
    $("insp-rel-endpoints").textContent = `${fromNode ? nodeDisplay(fromNode) : "#" + rel.from_node?.id} → ${toNode ? nodeDisplay(toNode) : "#" + rel.to_node?.id}`;
    $("edit-rel-id").value = String(rel.id);
    $("edit-rel-type").value = rel.type || "";
    $("edit-rel-unique").checked = !!rel.to_node_is_unique;
    $("edit-rel-props").value = JSON.stringify(rel.properties || {}, null, 2);
  }

  function clearInspector() {
    state.selectedNode = null;
    state.selectedRel = null;
    canvas.setSelection(null, null);
    $("inspector-node").style.display = "none";
    $("inspector-rel").style.display = "none";
    $("inspector-empty").style.display = "block";
  }

  function clearHighlights() {
    document.querySelectorAll(".path-card").forEach((c) => c.classList.remove("active"));
    const combinedBtn = $("btn-show-combined-sql");
    if (state.lastQueryResult && state.lastQueryResult.sql && combinedBtn.style.display !== "none") {
      $("sql-output").textContent = state.lastQueryResult.sql.sql || "-- 未能生成 SQL";
    }
    $("sql-warnings").style.display = "";
    combinedBtn.style.display = "none";
    const impactBox = $("impact-summary-box");
    if (impactBox) {
      impactBox.style.display = "none";
      impactBox.textContent = "";
    }
    canvas.setHighlights({
      startIds: state.startIds,
      endIds: state.endIds,
      pathNodeIds: [],
      pathRelIds: [],
    });
  }

  function bindUI() {
    // Tabs
    document.querySelectorAll(".tab").forEach((btn) => {
      btn.addEventListener("click", () => {
        document.querySelectorAll(".tab").forEach((b) => b.classList.remove("active"));
        document.querySelectorAll(".tab-content").forEach((c) => c.classList.remove("active"));
        btn.classList.add("active");
        $("tab-" + btn.dataset.tab).classList.add("active");
      });
    });

    $("btn-refresh").onclick = () => {
      loadHealth();
      loadRDSTables();
      loadGraph(false);
    };
    $("search-input").oninput = (e) => canvas.setSearch(e.target.value);

    // Canvas controls
    $("btn-fit").onclick = () => canvas.fitToView();
    $("btn-relayout").onclick = () => loadGraph(true);
    $("btn-zoom-in").onclick = () => canvas.zoomBy(1.2);
    $("btn-zoom-out").onclick = () => canvas.zoomBy(0.82);
    $("btn-export-svg").onclick = () => {
      const svgText = canvas.exportSVG();
      const blob = new Blob([svgText], { type: "image/svg+xml;charset=utf-8" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `songkey-graph-${new Date().toISOString().slice(0, 10)}.svg`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
      showToast("SVG 图谱已导出");
    };
    $("btn-clear-highlight").onclick = () => {
      clearHighlights();
      showToast("画布高亮已清除");
    };
    $("toggle-same-table").onchange = (e) => canvas.setShowSameTable(e.target.checked);

    // Start / End chip controls
    $("select-add-start").onchange = (e) => {
      if (e.target.value) {
        addStartId(parseInt(e.target.value, 10));
        e.target.value = "";
      }
    };
    $("select-add-end").onchange = (e) => {
      if (e.target.value) {
        addEndId(parseInt(e.target.value, 10));
        e.target.value = "";
      }
    };
    $("btn-swap-endpoints").onclick = () => {
      const prevStarts = state.startIds;
      state.startIds = state.endIds;
      state.endIds = prevStarts;
      renderChips();
      syncHighlights();
      if (state.lastQueryResult && state.startIds.length > 0 && state.endIds.length > 0) {
        runQueryPath();
      } else {
        resetQueryOutput();
      }
    };
    $("check-is-direct").onchange = () => {
      if (state.lastQueryResult && state.startIds.length > 0 && state.endIds.length > 0) {
        runQueryPath();
      }
    };
    $("btn-clear-starts").onclick = () => {
      state.startIds = [];
      resetQueryOutput();
      renderChips();
      syncHighlights();
    };
    $("btn-clear-ends").onclick = () => {
      state.endIds = [];
      resetQueryOutput();
      renderChips();
      syncHighlights();
    };

    $("btn-show-combined-sql").onclick = () => {
      document.querySelectorAll(".path-card").forEach((c) => c.classList.remove("active"));
      $("btn-show-combined-sql").style.display = "none";
      $("sql-warnings").style.display = "";
      if (state.lastQueryResult && state.lastQueryResult.sql) {
        $("sql-output").textContent = state.lastQueryResult.sql.sql || "-- 未能生成 SQL";
      }
      syncHighlights();
    };

    $("btn-query-path").onclick = runQueryPath;
    for (const hopId of ["input-min-hops", "input-max-hops"]) {
      $(hopId).addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          runQueryPath();
        }
      });
    }
    $("select-join-type").onchange = () => {
      if (state.lastQueryResult && state.startIds.length > 0 && state.endIds.length > 0) {
        runQueryPath();
      }
    };
    $("select-dialect").onchange = () => {
      if (state.lastQueryResult && state.startIds.length > 0 && state.endIds.length > 0) {
        runQueryPath();
      }
    };
    $("btn-copy-sql").onclick = async () => {
      const txt = $("sql-output").textContent;
      try {
        if (navigator.clipboard && navigator.clipboard.writeText) {
          await navigator.clipboard.writeText(txt);
        } else {
          const ta = document.createElement("textarea");
          ta.value = txt;
          ta.style.position = "fixed";
          ta.style.left = "-9999px";
          document.body.appendChild(ta);
          ta.select();
          const ok = document.execCommand("copy");
          document.body.removeChild(ta);
          if (!ok) {
            throw new Error("copy command failed");
          }
        }
        showToast("SQL 已复制到剪贴板");
      } catch (_) {
        showToast("请手动选中 SQL 文本框复制", true);
      }
    };

    // Export / Import Graph JSON
    $("btn-export-graph").onclick = async () => {
      try {
        const res = await api("/exportGraph");
        const snap = res.attach && res.attach.result;
        const blob = new Blob([JSON.stringify(snap, null, 2)], { type: "application/json" });
        const url = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = url;
        a.download = `songkey-graph-${new Date().toISOString().slice(0, 10)}.json`;
        document.body.appendChild(a);
        a.click();
        document.body.removeChild(a);
        URL.revokeObjectURL(url);
        showToast("图谱快照已导出");
      } catch (err) {
        showToast("导出失败: " + err.message, true);
      }
    };

    let importReplaceNext = false;
    $("btn-import-graph").onclick = (e) => {
      importReplaceNext = !!(e && e.shiftKey);
      $("import-file-input").click();
    };
    $("btn-clear-graph").onclick = async () => {
      if (!window.confirm("确定要清空当前图谱中的全部节点和关系吗？此操作不可撤销。")) {
        return;
      }
      try {
        const res = await api("/clearGraph", "POST", {});
        const r = (res.attach && res.attach.result) || {};
        state.startIds = [];
        state.endIds = [];
        resetQueryOutput();
        clearInspector();
        await loadGraph(true);
        showToast(`图谱已清空：删除节点 ${r.deleted_nodes || 0} 个，关系 ${r.deleted_relations || 0} 条`);
      } catch (err) {
        showToast("清空图谱失败: " + err.message, true);
      }
    };
    $("import-file-input").onchange = async (e) => {
      const file = e.target.files && e.target.files[0];
      const forceReplace = importReplaceNext;
      importReplaceNext = false;
      e.target.value = "";
      if (!file) return;
      try {
        const text = await file.text();
        const payload = JSON.parse(text);
        if (!payload || typeof payload !== "object" || Array.isArray(payload)) {
          throw new Error("快照文件必须是 JSON 对象");
        }
        if (forceReplace && !payload.mode) {
          payload.mode = "replace";
        }
        const res = await api("/importGraph", "POST", payload);
        const r = (res.attach && res.attach.result) || {};
        if (payload && String(payload.mode || "").toLowerCase() === "replace") {
          state.startIds = [];
          state.endIds = [];
          resetQueryOutput();
          clearInspector();
        }
        showToast(`导入成功：节点 ${r.imported_nodes || 0} 个，关系 ${r.imported_relations || 0} 条`);
        await loadGraph(true);
      } catch (err) {
        showToast("导入失败: " + err.message, true);
      }
    };

    window.addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        const searchEl = $("search-input");
        if (searchEl && searchEl.value) {
          searchEl.value = "";
          canvas.setSearch("");
        }
        clearInspector();
      }
    });

    // Presets
    $("preset-ecom").onclick = () => {
      const s = findNodeByLabelAndName("users", "id");
      const e = findNodeByLabelAndName("categories", "name");
      if (!s || !e) {
        showToast("当前图谱中未找到 users.id 或 categories.name", true);
        return;
      }
      state.startIds = [s.id];
      state.endIds = [e.id];
      $("input-min-hops").value = "1";
      $("input-max-hops").value = "10";
      renderChips();
      runQueryPath();
    };

    $("preset-degree-fail").onclick = () => {
      const s = findNodeByLabelAndName("users", "id");
      const e = findNodeByLabelAndName("user_roles", "granted_at");
      if (!s || !e) {
        showToast("未找到 user_roles.granted_at 示例节点", true);
        return;
      }
      state.startIds = [s.id];
      state.endIds = [e.id];
      $("input-min-hops").value = "1";
      $("input-max-hops").value = "6";
      renderChips();
      runQueryPath();
    };

    $("preset-degree-ok").onclick = () => {
      const s1 = findNodeByLabelAndName("users", "id");
      const s2 = findNodeByLabelAndName("roles", "id");
      const e = findNodeByLabelAndName("user_roles", "granted_at");
      if (!s1 || !s2 || !e) {
        showToast("未找到 user_roles.granted_at 示例节点", true);
        return;
      }
      state.startIds = [s1.id, s2.id];
      state.endIds = [e.id];
      $("input-min-hops").value = "1";
      $("input-max-hops").value = "6";
      renderChips();
      runQueryPath();
    };

    // Create Node
    $("form-create-node").onsubmit = async (e) => {
      e.preventDefault();
      let props = {};
      try {
        props = parsePropertiesJSON($("create-node-props").value);
      } catch (err) {
        showToast("扩展属性格式不正确: " + err.message, true);
        return;
      }
      const name = $("create-node-name").value.trim();
      const deg = parseInt($("create-node-degree").value || "1", 10);
      if (isNaN(deg) || deg < 1) {
        showToast("所需入度 (Degree) 必须为 >= 1 的整数", true);
        return;
      }
      props.name = name;
      try {
        await api("/createNode", "POST", [
          {
            label: $("create-node-label").value.trim(),
            name,
            unique: $("create-node-unique").checked,
            degree: deg,
            properties: props,
          },
        ]);
        showToast("节点创建成功");
        $("form-create-node").reset();
        $("create-node-degree").value = "1";
        await loadGraph(false);
      } catch (err) {
        showToast("创建节点失败: " + err.message, true);
      }
    };

    // Create Relation
    $("create-rel-to").onchange = (e) => {
      const toId = parseInt(e.target.value, 10);
      const toNode = !isNaN(toId) ? state.nodes.find((n) => n.id === toId) : null;
      $("create-rel-unique").checked = !!(toNode && toNode.unique);
    };

    $("form-create-rel").onsubmit = async (e) => {
      e.preventDefault();
      const fromId = parseInt($("create-rel-from").value, 10);
      const toId = parseInt($("create-rel-to").value, 10);
      if (isNaN(fromId) || isNaN(toId)) {
        showToast("请选择起始节点与目标节点", true);
        return;
      }
      const relType = $("create-rel-type").value.trim() || "FK";
      const toUnique = $("create-rel-unique").checked;
      const bidirectional = $("create-rel-bidirectional").checked;
      let props = {};
      try {
        props = parsePropertiesJSON($("create-rel-props").value);
      } catch (err) {
        showToast("扩展属性格式不正确: " + err.message, true);
        return;
      }
      try {
        await api("/createRelation", "POST", {
          from_node: { id: fromId },
          to_node: { id: toId },
          type: relType,
          to_node_is_unique: toUnique,
          properties: props,
        });
        if (bidirectional && fromId !== toId) {
          const fromNode = state.nodes.find((n) => n.id === fromId);
          await api("/createRelation", "POST", {
            from_node: { id: toId },
            to_node: { id: fromId },
            type: relType,
            to_node_is_unique: !!(fromNode && fromNode.unique),
            properties: props,
          });
        }
        $("create-rel-props").value = "";
        showToast(bidirectional ? "双向关系创建成功" : "关系创建成功");
        await loadGraph(false);
      } catch (err) {
        showToast("创建关系失败: " + err.message, true);
      }
    };

    // Inspector quick actions & forms
    $("btn-insp-add-start").onclick = () => {
      if (state.selectedNode) {
        const added = addStartId(state.selectedNode.id);
        if (!added) showToast("该字段已在起点列表中");
      }
    };
    $("btn-insp-add-end").onclick = () => {
      if (state.selectedNode) {
        const added = addEndId(state.selectedNode.id);
        if (!added) showToast("该字段已在终点列表中");
      }
    };
    $("btn-insp-rel-from").onclick = () => {
      if (state.selectedNode) {
        $("create-rel-from").value = String(state.selectedNode.id);
        document.querySelector('.tab[data-tab="crud"]').click();
      }
    };
    $("btn-insp-rel-to").onclick = () => {
      if (state.selectedNode) {
        $("create-rel-to").value = String(state.selectedNode.id);
        $("create-rel-unique").checked = !!state.selectedNode.unique;
        document.querySelector('.tab[data-tab="crud"]').click();
      }
    };

    const runImpact = async (direction) => {
      if (!state.selectedNode) return;
      try {
        const res = await api("/impactAnalysis", "POST", {
          node_id: state.selectedNode.id,
          direction,
          max_depth: 4,
          include_same_table: $("toggle-same-table").checked,
        });
        const r = (res.attach && res.attach.result) || {};
        const nodes = r.nodes || [];
        const rels = r.relations || [];
        const originId = r.origin ? r.origin.id : state.selectedNode.id;

        canvas.setHighlights({
          startIds: direction === "upstream" ? [] : [originId],
          endIds: direction === "upstream" ? [originId] : [],
          pathNodeIds: nodes.map((n) => n.id),
          pathRelIds: rels.map((x) => x.id),
        });

        const dirLabel = direction === "downstream" ? "下游影响" : direction === "upstream" ? "上游溯源" : "双向关联";
        const tables = (r.impacted_tables || []).join(", ") || "无其他表";
        const depthDesc = (r.by_depth || []).map((g) => `D${g.depth}:${(g.nodes || []).length}字段`).join(" · ");
        const box = $("impact-summary-box");
        box.style.display = "block";
        box.textContent = `${dirLabel}：波及表 [${tables}]；共 ${Math.max(0, nodes.length - 1)} 个关联字段${depthDesc ? " (" + depthDesc + ")" : ""}`;
        showToast("影响分析已高亮显示在画布");
      } catch (err) {
        showToast("影响分析失败: " + err.message, true);
      }
    };
    $("btn-insp-impact-down").onclick = () => runImpact("downstream");
    $("btn-insp-impact-up").onclick = () => runImpact("upstream");
    $("btn-insp-impact-both").onclick = () => runImpact("both");
    $("btn-insp-clear-highlight").onclick = () => {
      clearHighlights();
      showToast("已清除高亮");
    };

    $("form-edit-node").onsubmit = async (e) => {
      e.preventDefault();
      let props = {};
      try {
        props = parsePropertiesJSON($("edit-node-props").value);
      } catch (err) {
        showToast("属性 JSON 格式不正确: " + err.message, true);
        return;
      }
      const name = $("edit-node-name").value.trim();
      const deg = parseInt($("edit-node-degree").value || "1", 10);
      if (isNaN(deg) || deg < 1) {
        showToast("所需入度 (Degree) 必须为 >= 1 的整数", true);
        return;
      }
      props.name = name;
      props.degree = String(deg);
      try {
        await api("/setNode", "POST", [
          {
            id: parseInt($("edit-node-id").value, 10),
            label: $("edit-node-label").value.trim(),
            name,
            unique: $("edit-node-unique").checked,
            degree: deg,
            properties: props,
            replace_properties: true,
          },
        ]);
        showToast("节点更新成功");
        await loadGraph(false);
      } catch (err) {
        showToast("更新节点失败: " + err.message, true);
      }
    };

    $("btn-delete-node").onclick = async () => {
      const id = parseInt($("edit-node-id").value, 10);
      if (isNaN(id)) return;
      try {
        await api("/deleteNodes", "POST", [{ id }]);
        showToast("节点已删除");
        clearInspector();
        await loadGraph(false);
      } catch (err) {
        showToast("删除节点失败: " + err.message, true);
      }
    };

    $("form-edit-rel").onsubmit = async (e) => {
      e.preventDefault();
      let props = {};
      try {
        props = parsePropertiesJSON($("edit-rel-props").value);
      } catch (err) {
        showToast("关系属性 JSON 格式不正确: " + err.message, true);
        return;
      }
      try {
        await api("/setRelation", "POST", {
          id: parseInt($("edit-rel-id").value, 10),
          to_node_is_unique: $("edit-rel-unique").checked,
          properties: props,
          replace_properties: true,
        });
        showToast("关系更新成功");
        await loadGraph(false);
      } catch (err) {
        showToast("更新关系失败: " + err.message, true);
      }
    };

    $("btn-delete-rel").onclick = async () => {
      const id = parseInt($("edit-rel-id").value, 10);
      if (isNaN(id)) return;
      try {
        await api("/deleteRelations", "POST", { ids: [id] });
        showToast("关系已删除");
        clearInspector();
        await loadGraph(false);
      } catch (err) {
        showToast("删除关系失败: " + err.message, true);
      }
    };

    // RDS tab actions
    $("input-db-name").addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        $("btn-change-db").click();
      }
    });
    $("btn-change-db").onclick = async () => {
      const dbName = $("input-db-name").value.trim();
      if (!dbName) {
        showToast("请输入目标数据库名称", true);
        return;
      }
      try {
        await api(`/changeRdsDb?dbName=${encodeURIComponent(dbName)}`);
        state.selectedTables.clear();
        const syncBox = $("sync-result-box");
        syncBox.style.display = "none";
        syncBox.textContent = "";
        $("rds-fields-preview").innerHTML = '<div class="empty-hint">点击上方任意表名可查看字段结构</div>';
        showToast(`已切换数据库为 ${dbName}`);
        await loadHealth();
        await loadRDSTables();
      } catch (err) {
        showToast("切换数据库失败: " + err.message, true);
      }
    };

    $("btn-select-all-tables").onclick = () => {
      state.tables.forEach((t) => state.selectedTables.add(t));
      renderTableChecklist();
    };
    $("btn-clear-tables").onclick = () => {
      state.selectedTables.clear();
      renderTableChecklist();
    };

    $("btn-sync-rds").onclick = async () => {
      try {
        const res = await api("/syncRdsToGraph", "POST", {
          tables: Array.from(state.selectedTables),
          import_foreign_keys: $("sync-opt-fk").checked,
          link_table_fields: $("sync-opt-intra").checked,
          infer_relations: $("sync-opt-infer").checked,
          clear_existing: $("sync-opt-clear").checked,
        });
        const r = (res.attach && res.attach.result) || {};
        const box = $("sync-result-box");
        box.style.display = "block";
        box.textContent = `同步成功 (${r.database})：表 ${(r.synced_tables || []).length} 张，节点 ${r.node_count} 个，关系 ${r.relation_count} 条`;
        if ($("sync-opt-clear").checked) {
          state.startIds = [];
          state.endIds = [];
          resetQueryOutput();
          clearInspector();
        }
        showToast("RDS 元数据已同步至图谱");
        await loadGraph(true);
      } catch (err) {
        showToast("同步失败: " + err.message, true);
      }
    };

    // DDL Import tab actions
    $("btn-fill-sample-ddl").onclick = () => {
      $("ddl-input").value = [
        "CREATE TABLE departments (",
        "  id BIGINT PRIMARY KEY AUTO_INCREMENT,",
        "  dept_name VARCHAR(64) NOT NULL UNIQUE COMMENT '部门名称'",
        ");",
        "",
        "CREATE TABLE employees (",
        "  id BIGINT PRIMARY KEY AUTO_INCREMENT,",
        "  dept_id BIGINT NOT NULL,",
        "  full_name VARCHAR(64) NOT NULL,",
        "  CONSTRAINT fk_emp_dept FOREIGN KEY (dept_id) REFERENCES departments(id)",
        ");",
        "",
        "CREATE TABLE project_members (",
        "  emp_id BIGINT NOT NULL,",
        "  project_id BIGINT NOT NULL,",
        "  role_title VARCHAR(64) NOT NULL,",
        "  PRIMARY KEY (emp_id, project_id),",
        "  FOREIGN KEY (emp_id) REFERENCES employees(id)",
        ");",
      ].join("\n");
    };

    $("ddl-input").addEventListener("keydown", (e) => {
      if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
        e.preventDefault();
        $("btn-import-ddl").click();
      }
    });
    $("btn-import-ddl").onclick = async () => {
      const ddl = $("ddl-input").value.trim();
      if (!ddl) {
        showToast("请先输入 CREATE TABLE DDL 语句", true);
        return;
      }
      try {
        const res = await api("/importDdl", "POST", {
          ddl,
          import_foreign_keys: $("ddl-opt-fk").checked,
          link_table_fields: $("ddl-opt-intra").checked,
          infer_relations: $("ddl-opt-infer").checked,
          clear_existing: $("ddl-opt-clear").checked,
        });
        const r = (res.attach && res.attach.result) || {};
        const box = $("ddl-result-box");
        box.style.display = "block";
        box.textContent = `DDL 导入成功：表 ${(r.synced_tables || []).length} 张 (${(r.synced_tables || []).join(", ")})，节点 ${r.node_count} 个，关系 ${r.relation_count} 条`;
        if ($("ddl-opt-clear").checked) {
          state.startIds = [];
          state.endIds = [];
          resetQueryOutput();
          clearInspector();
        }
        showToast("DDL 解析并导入成功");
        await loadGraph(true);
      } catch (err) {
        showToast("DDL 导入失败: " + err.message, true);
      }
    };
  }

  async function init() {
    canvas = new window.SongKeyGraphCanvas($("graph-container"), $("graph-svg"), {
      onSelectNode: showNodeInspector,
      onSelectRelation: showRelationInspector,
      onClearSelection: clearInspector,
      onQuickEndpoint: (node, evt) => {
        if ((evt && evt.shiftKey) || (state.startIds.length === 0 && !state.startIds.includes(node.id))) {
          const added = addStartId(node.id);
          showToast((added ? "已添加起点: " : "该字段已在起点中: ") + nodeDisplay(node));
        } else {
          const added = addEndId(node.id);
          showToast((added ? "已添加终点: " : "该字段已在终点中: ") + nodeDisplay(node));
        }
      },
    });
    bindUI();
    await loadHealth();
    await loadRDSTables();
    await loadGraph(true);
  }

  window.addEventListener("DOMContentLoaded", init);
})();
