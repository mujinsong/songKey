(function (global) {
  "use strict";

  const SVG_NS = "http://www.w3.org/2000/svg";
  const NODE_W = 166;
  const NODE_H = 38;
  const NODE_GAP_Y = 12;
  const TABLE_PAD_X = 16;
  const TABLE_HEADER_H = 28;
  const TABLE_PAD_BOTTOM = 14;
  const GRID_GAP_X = 76;
  const GRID_GAP_Y = 54;

  function createEl(tag, attrs = {}) {
    const el = document.createElementNS(SVG_NS, tag);
    for (const [k, v] of Object.entries(attrs)) {
      el.setAttribute(k, String(v));
    }
    return el;
  }

  class GraphCanvas {
    constructor(containerEl, svgEl, callbacks = {}) {
      this.container = containerEl;
      this.svg = svgEl;
      this.callbacks = callbacks;

      this.nodes = [];
      this.relations = [];
      this.nodeMap = new Map();
      this.positions = new Map();

      this.startSet = new Set();
      this.endSet = new Set();
      this.highlightNodeSet = new Set();
      this.highlightRelSet = new Set();
      this.selectedNodeId = null;
      this.selectedRelId = null;
      this.searchTerm = "";
      this.showSameTable = true;

      this.pan = { x: 40, y: 40 };
      this.zoom = 1;
      this.draggingNodeId = null;
      this.draggingTable = null;
      this.panning = false;
      this.didPan = false;
      this.dragStart = { x: 0, y: 0 };

      this._initSvgDefs();
      this._bindEvents();
    }

    _initSvgDefs() {
      this.svg.innerHTML = "";
      const defs = createEl("defs");

      const makeMarker = (id, color) => {
        const marker = createEl("marker", {
          id,
          viewBox: "0 0 10 10",
          refX: 8,
          refY: 5,
          markerWidth: 6,
          markerHeight: 6,
          orient: "auto-start-reverse",
        });
        marker.appendChild(
          createEl("path", { d: "M 0 1 L 10 5 L 0 9 z", fill: color })
        );
        return marker;
      };

      defs.appendChild(makeMarker("arrow-default", "#64748b"));
      defs.appendChild(makeMarker("arrow-same", "#475569"));
      defs.appendChild(makeMarker("arrow-inferred", "#0891b2"));
      defs.appendChild(makeMarker("arrow-highlight", "#818cf8"));
      defs.appendChild(makeMarker("arrow-selected", "#f472b6"));
      this.svg.appendChild(defs);

      this.viewport = createEl("g", { id: "graph-viewport" });
      this.layerGroups = createEl("g");
      this.layerEdges = createEl("g");
      this.layerNodes = createEl("g");
      this.viewport.appendChild(this.layerGroups);
      this.viewport.appendChild(this.layerEdges);
      this.viewport.appendChild(this.layerNodes);
      this.svg.appendChild(this.viewport);
    }

    _bindEvents() {
      this.container.addEventListener("mousedown", (e) => {
        if (e.target === this.svg || e.target === this.container) {
          this.panning = true;
          this.didPan = false;
          this.dragStart = { x: e.clientX - this.pan.x, y: e.clientY - this.pan.y };
        }
      });

      this.svg.addEventListener("click", (e) => {
        if ((e.target === this.svg || e.target === this.container) && !this.didPan) {
          if (this.callbacks.onClearSelection) {
            this.callbacks.onClearSelection();
          }
        }
      });

      window.addEventListener("mousemove", (e) => {
        if (this.draggingNodeId !== null) {
          const rect = this.container.getBoundingClientRect();
          const wx = (e.clientX - rect.left - this.pan.x) / this.zoom;
          const wy = (e.clientY - rect.top - this.pan.y) / this.zoom;
          this.positions.set(this.draggingNodeId, {
            x: wx - NODE_W / 2,
            y: wy - NODE_H / 2,
          });
          this.render();
          return;
        }
        if (this.draggingTable !== null) {
          const rect = this.container.getBoundingClientRect();
          const wx = (e.clientX - rect.left - this.pan.x) / this.zoom;
          const wy = (e.clientY - rect.top - this.pan.y) / this.zoom;
          const dx = wx - this.draggingTable.lastX;
          const dy = wy - this.draggingTable.lastY;
          this.draggingTable.lastX = wx;
          this.draggingTable.lastY = wy;
          for (const n of this.nodes) {
            if ((n.label || "default") === this.draggingTable.table) {
              const p = this.positions.get(n.id);
              if (p) {
                this.positions.set(n.id, { x: p.x + dx, y: p.y + dy });
              }
            }
          }
          this.render();
          return;
        }
        if (this.panning) {
          const nextX = e.clientX - this.dragStart.x;
          const nextY = e.clientY - this.dragStart.y;
          if (Math.abs(nextX - this.pan.x) > 3 || Math.abs(nextY - this.pan.y) > 3) {
            this.didPan = true;
          }
          this.pan.x = nextX;
          this.pan.y = nextY;
          this._applyTransform();
        }
      });

      window.addEventListener("mouseup", () => {
        this.draggingNodeId = null;
        this.draggingTable = null;
        this.panning = false;
      });

      this.container.addEventListener(
        "wheel",
        (e) => {
          e.preventDefault();
          const factor = e.deltaY < 0 ? 1.1 : 0.9;
          const nextZoom = Math.min(2.6, Math.max(0.25, this.zoom * factor));
          const rect = this.container.getBoundingClientRect();
          const cx = e.clientX - rect.left;
          const cy = e.clientY - rect.top;
          this.pan.x = cx - ((cx - this.pan.x) * nextZoom) / this.zoom;
          this.pan.y = cy - ((cy - this.pan.y) * nextZoom) / this.zoom;
          this.zoom = nextZoom;
          this._applyTransform();
        },
        { passive: false }
      );
    }

    _applyTransform() {
      this.viewport.setAttribute(
        "transform",
        `translate(${this.pan.x}, ${this.pan.y}) scale(${this.zoom})`
      );
    }

    setData(nodes, relations, relayout = false) {
      this.nodes = Array.isArray(nodes) ? nodes : [];
      this.relations = Array.isArray(relations) ? relations : [];
      this.nodeMap.clear();
      for (const n of this.nodes) {
        this.nodeMap.set(n.id, n);
      }

      if (relayout || this.positions.size === 0) {
        this.computeLayout();
      } else {
        // Layout only newly added nodes if positions already exist
        let missing = false;
        for (const n of this.nodes) {
          if (!this.positions.has(n.id)) {
            missing = true;
            break;
          }
        }
        if (missing) {
          this.computeLayout();
        }
      }
      this.render();
    }

    computeLayout() {
      this.positions.clear();
      const byTable = new Map();
      for (const n of this.nodes) {
        const tbl = n.label || "default";
        if (!byTable.has(tbl)) byTable.set(tbl, []);
        byTable.get(tbl).push(n);
      }

      const tables = Array.from(byTable.keys()).sort();
      const cols = Math.max(1, Math.ceil(Math.sqrt(tables.length)));
      const colWidths = NODE_W + TABLE_PAD_X * 2 + GRID_GAP_X;
      const colHeights = new Array(cols).fill(20);

      tables.forEach((tbl, idx) => {
        const col = idx % cols;
        const fields = byTable.get(tbl);
        fields.sort((a, b) => {
          if (a.unique !== b.unique) return a.unique ? -1 : 1;
          return a.id - b.id;
        });

        const baseX = 20 + col * colWidths + TABLE_PAD_X;
        let curY = colHeights[col] + TABLE_HEADER_H;

        for (const n of fields) {
          this.positions.set(n.id, { x: baseX, y: curY });
          curY += NODE_H + NODE_GAP_Y;
        }

        const boxH = TABLE_HEADER_H + fields.length * (NODE_H + NODE_GAP_Y) - NODE_GAP_Y + TABLE_PAD_BOTTOM;
        colHeights[col] += boxH + GRID_GAP_Y;
      });
    }

    fitToView() {
      if (this.nodes.length === 0) return;
      let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
      for (const n of this.nodes) {
        const p = this.positions.get(n.id);
        if (!p) continue;
        minX = Math.min(minX, p.x - TABLE_PAD_X);
        minY = Math.min(minY, p.y - TABLE_HEADER_H);
        maxX = Math.max(maxX, p.x + NODE_W + TABLE_PAD_X);
        maxY = Math.max(maxY, p.y + NODE_H + TABLE_PAD_BOTTOM);
      }
      if (!isFinite(minX)) return;
      const rect = this.container.getBoundingClientRect();
      const width = Math.max(200, rect.width);
      const height = Math.max(200, rect.height);
      const gw = Math.max(100, maxX - minX);
      const gh = Math.max(100, maxY - minY);
      const scale = Math.min(1.15, Math.min((width - 60) / gw, (height - 60) / gh));
      this.zoom = Math.max(0.3, scale);
      this.pan.x = (width - gw * this.zoom) / 2 - minX * this.zoom;
      this.pan.y = (height - gh * this.zoom) / 2 - minY * this.zoom;
      this._applyTransform();
    }

    zoomBy(factor) {
      const rect = this.container.getBoundingClientRect();
      const cx = rect.width / 2;
      const cy = rect.height / 2;
      const nextZoom = Math.min(2.6, Math.max(0.25, this.zoom * factor));
      this.pan.x = cx - ((cx - this.pan.x) * nextZoom) / this.zoom;
      this.pan.y = cy - ((cy - this.pan.y) * nextZoom) / this.zoom;
      this.zoom = nextZoom;
      this._applyTransform();
    }

    setHighlights({ startIds, endIds, pathNodeIds, pathRelIds }) {
      this.startSet = new Set(startIds || []);
      this.endSet = new Set(endIds || []);
      this.highlightNodeSet = new Set(pathNodeIds || []);
      this.highlightRelSet = new Set(pathRelIds || []);
      this.render();
    }

    setSelection(nodeId, relId) {
      this.selectedNodeId = nodeId;
      this.selectedRelId = relId;
      this.render();
    }

    setSearch(term) {
      this.searchTerm = (term || "").trim().toLowerCase();
      this.render();
    }

    setShowSameTable(show) {
      this.showSameTable = !!show;
      this.render();
    }

    render() {
      this.layerGroups.innerHTML = "";
      this.layerEdges.innerHTML = "";
      this.layerNodes.innerHTML = "";

      // 1. Render Table Cluster Boxes
      const tableBounds = new Map();
      for (const n of this.nodes) {
        const pos = this.positions.get(n.id);
        if (!pos) continue;
        const tbl = n.label || "default";
        if (!tableBounds.has(tbl)) {
          tableBounds.set(tbl, {
            minX: pos.x,
            minY: pos.y,
            maxX: pos.x + NODE_W,
            maxY: pos.y + NODE_H,
          });
        } else {
          const b = tableBounds.get(tbl);
          b.minX = Math.min(b.minX, pos.x);
          b.minY = Math.min(b.minY, pos.y);
          b.maxX = Math.max(b.maxX, pos.x + NODE_W);
          b.maxY = Math.max(b.maxY, pos.y + NODE_H);
        }
      }

      for (const [tbl, b] of tableBounds.entries()) {
        const gx = b.minX - TABLE_PAD_X;
        const gy = b.minY - TABLE_HEADER_H;
        const gw = b.maxX - b.minX + TABLE_PAD_X * 2;
        const gh = b.maxY - b.minY + TABLE_HEADER_H + TABLE_PAD_BOTTOM;
        const groupRect = createEl("rect", {
          x: gx,
          y: gy,
          width: gw,
          height: gh,
          class: "table-group-rect",
        });
        const title = createEl("text", {
          x: gx + 12,
          y: gy + 19,
          class: "table-group-title",
        });
        title.textContent = tbl;

        const startTableDrag = (e) => {
          e.stopPropagation();
          const rect = this.container.getBoundingClientRect();
          const wx = (e.clientX - rect.left - this.pan.x) / this.zoom;
          const wy = (e.clientY - rect.top - this.pan.y) / this.zoom;
          this.draggingTable = { table: tbl, lastX: wx, lastY: wy };
        };
        groupRect.addEventListener("mousedown", startTableDrag);
        title.addEventListener("mousedown", startTableDrag);

        this.layerGroups.appendChild(groupRect);
        this.layerGroups.appendChild(title);
      }

      // 2. Render Edges
      const pairCounts = new Map();
      for (const rel of this.relations) {
        if (!rel.from_node || !rel.to_node) continue;
        const k = [rel.from_node.id, rel.to_node.id].sort().join("-");
        pairCounts.set(k, (pairCounts.get(k) || 0) + 1);
      }
      const pairSeen = new Map();

      for (const rel of this.relations) {
        if (!rel.from_node || !rel.to_node) continue;
        const isHighlighted = this.highlightRelSet.has(rel.id);
        const isSelected = this.selectedRelId === rel.id;
        if (!this.showSameTable && rel.type === "SAME_TABLE" && !isHighlighted && !isSelected) {
          continue;
        }

        const p1 = this.positions.get(rel.from_node.id);
        const p2 = this.positions.get(rel.to_node.id);
        if (!p1 || !p2) continue;

        const c1 = { x: p1.x + NODE_W / 2, y: p1.y + NODE_H / 2 };
        const c2 = { x: p2.x + NODE_W / 2, y: p2.y + NODE_H / 2 };

        // Anchor points at node border
        const dx = c2.x - c1.x;
        const dy = c2.y - c1.y;
        const startPt = this._rectAnchor(c1, dx, dy);
        const endPt = this._rectAnchor(c2, -dx, -dy);

        const pairKey = [rel.from_node.id, rel.to_node.id].sort().join("-");
        const idx = pairSeen.get(pairKey) || 0;
        pairSeen.set(pairKey, idx + 1);
        const total = pairCounts.get(pairKey) || 1;
        const curveOffset = total > 1 ? (idx % 2 === 0 ? 22 : -22) : (rel.type === "SAME_TABLE" ? -18 : 12);

        const mx = (startPt.x + endPt.x) / 2;
        const my = (startPt.y + endPt.y) / 2;
        const len = Math.hypot(dx, dy) || 1;
        const nx = (-dy / len) * curveOffset;
        const ny = (dx / len) * curveOffset;
        const cx = mx + nx;
        const cy = my + ny;

        const pathD = `M ${startPt.x.toFixed(1)} ${startPt.y.toFixed(1)} Q ${cx.toFixed(1)} ${cy.toFixed(1)} ${endPt.x.toFixed(1)} ${endPt.y.toFixed(1)}`;
        let cls = "edge-line edge-fk";
        let marker = "url(#arrow-default)";
        if (rel.type === "SAME_TABLE") {
          cls = "edge-line edge-same";
          marker = "url(#arrow-same)";
        } else if (rel.type === "INFERRED_FK") {
          cls = "edge-line edge-inferred";
          marker = "url(#arrow-inferred)";
        }
        if (isHighlighted) {
          cls += " edge-highlight";
          marker = "url(#arrow-highlight)";
        }
        if (isSelected) {
          cls += " edge-selected";
          marker = "url(#arrow-selected)";
        }

        const edgeEl = createEl("path", {
          d: pathD,
          class: cls,
          "marker-end": marker,
        });
        edgeEl.addEventListener("click", (e) => {
          e.stopPropagation();
          if (this.callbacks.onSelectRelation) {
            this.callbacks.onSelectRelation(rel);
          }
        });
        this.layerEdges.appendChild(edgeEl);

        if (rel.type !== "SAME_TABLE" || isHighlighted || isSelected) {
          const lx = (startPt.x + 2 * cx + endPt.x) / 4;
          const ly = (startPt.y + 2 * cy + endPt.y) / 4;
          const lbl = createEl("text", {
            x: lx,
            y: ly - 4,
            "text-anchor": "middle",
            class: isHighlighted ? "edge-label highlight" : "edge-label",
          });
          lbl.textContent = rel.type || "REL";
          this.layerEdges.appendChild(lbl);
        }
      }

      // 3. Render Nodes
      for (const n of this.nodes) {
        const pos = this.positions.get(n.id);
        if (!pos) continue;

        const g = createEl("g", { transform: `translate(${pos.x}, ${pos.y})` });
        const fieldName = n.name || (n.properties && n.properties.name) || `node_${n.id}`;
        const deg = n.degree || (n.properties && parseInt(n.properties.degree || "1", 10)) || 1;
        const hay = `${n.label}.${fieldName}`.toLowerCase();
        const matchesSearch = !this.searchTerm || hay.includes(this.searchTerm);

        let rectCls = "node-rect";
        if (n.unique) rectCls += " unique";
        if (deg > 1) rectCls += " deg-high";
        if (this.highlightNodeSet.has(n.id)) rectCls += " path-node";
        if (this.startSet.has(n.id)) rectCls += " start-node";
        if (this.endSet.has(n.id)) rectCls += " end-node";
        if (this.selectedNodeId === n.id) rectCls += " selected";
        if (!matchesSearch) rectCls += " dimmed";

        const rect = createEl("rect", {
          width: NODE_W,
          height: NODE_H,
          class: rectCls,
        });

        rect.addEventListener("mousedown", (e) => {
          e.stopPropagation();
          this.draggingNodeId = n.id;
        });
        rect.addEventListener("click", (e) => {
          e.stopPropagation();
          if (this.callbacks.onSelectNode) {
            this.callbacks.onSelectNode(n);
          }
        });

        const title = createEl("text", { x: 10, y: 16, class: "node-title" });
        title.textContent = fieldName.length > 18 ? fieldName.slice(0, 17) + "…" : fieldName;

        const badges = [`#${n.id}`];
        if (n.unique) badges.push("UNI");
        if (deg > 1) badges.push(`deg:${deg}`);
        if (n.properties && n.properties.type) badges.push(n.properties.type);

        const meta = createEl("text", { x: 10, y: 31, class: "node-meta" });
        const metaText = badges.join(" · ");
        meta.textContent = metaText.length > 26 ? metaText.slice(0, 25) + "…" : metaText;

        const tooltip = createEl("title");
        const tipParts = [`${n.label}.${fieldName}`];
        if (n.properties && n.properties.type) tipParts.push(`type: ${n.properties.type}`);
        if (n.unique) tipParts.push("unique");
        if (deg > 1) tipParts.push(`degree: ${deg}`);
        if (n.properties && n.properties.comment) tipParts.push(n.properties.comment);
        tooltip.textContent = tipParts.join(" | ");

        g.appendChild(tooltip);
        g.appendChild(rect);
        g.appendChild(title);
        g.appendChild(meta);
        this.layerNodes.appendChild(g);
      }

      this._applyTransform();
    }

    exportSVG() {
      let minX = 0, minY = 0, maxX = 800, maxY = 600;
      if (this.nodes.length > 0) {
        minX = Infinity; minY = Infinity; maxX = -Infinity; maxY = -Infinity;
        for (const n of this.nodes) {
          const p = this.positions.get(n.id);
          if (!p) continue;
          minX = Math.min(minX, p.x - TABLE_PAD_X - 24);
          minY = Math.min(minY, p.y - TABLE_HEADER_H - 24);
          maxX = Math.max(maxX, p.x + NODE_W + TABLE_PAD_X + 24);
          maxY = Math.max(maxY, p.y + NODE_H + TABLE_PAD_BOTTOM + 24);
        }
      }
      const w = Math.max(200, Math.ceil(maxX - minX));
      const h = Math.max(200, Math.ceil(maxY - minY));

      const clone = this.svg.cloneNode(true);
      clone.setAttribute("xmlns", SVG_NS);
      clone.setAttribute("width", String(w));
      clone.setAttribute("height", String(h));
      clone.setAttribute("viewBox", `${Math.floor(minX)} ${Math.floor(minY)} ${w} ${h}`);

      const vp = clone.querySelector("#graph-viewport");
      if (vp) {
        vp.setAttribute("transform", "translate(0, 0) scale(1)");
      }

      const bg = createEl("rect", {
        x: Math.floor(minX),
        y: Math.floor(minY),
        width: w,
        height: h,
        fill: "#0b1120",
      });
      clone.insertBefore(bg, clone.firstChild);

      const styleEl = createEl("style");
      styleEl.textContent = [
        "text { font-family: -apple-system, BlinkMacSystemFont, Segoe UI, sans-serif; }",
        ".table-group-rect { fill: rgba(30,41,59,0.72); stroke: #334155; stroke-width: 1.2; rx: 10; }",
        ".table-group-title { fill: #94a3b8; font-size: 12px; font-weight: 700; }",
        ".edge-line { fill: none; stroke-linecap: round; }",
        ".edge-fk { stroke: #475569; stroke-width: 1.6; }",
        ".edge-same { stroke: #334155; stroke-width: 1.1; stroke-dasharray: 4 3; }",
        ".edge-inferred { stroke: #0891b2; stroke-width: 1.5; stroke-dasharray: 6 3; }",
        ".edge-highlight { stroke: #818cf8; stroke-width: 3; stroke-dasharray: 8 4; }",
        ".edge-label { font-size: 9.5px; fill: #64748b; }",
        ".edge-label.highlight { fill: #c7d2fe; font-weight: 700; }",
        ".node-rect { fill: #1e293b; stroke: #475569; stroke-width: 1.4; rx: 7; }",
        ".node-rect.unique { stroke: #38bdf8; }",
        ".node-rect.deg-high { stroke: #ec4899; stroke-width: 1.8; }",
        ".node-rect.path-node { stroke: #818cf8; stroke-width: 2.4; fill: #262f52; }",
        ".node-rect.start-node { stroke: #10b981; stroke-width: 2.6; fill: #0f2f26; }",
        ".node-rect.end-node { stroke: #f59e0b; stroke-width: 2.6; fill: #33230c; }",
        ".node-title { fill: #f1f5f9; font-size: 12px; font-weight: 600; }",
        ".node-meta { fill: #94a3b8; font-size: 10px; }",
      ].join("\n");
      clone.insertBefore(styleEl, clone.firstChild);

      return new XMLSerializer().serializeToString(clone);
    }

    _rectAnchor(center, dx, dy) {
      if (dx === 0 && dy === 0) return center;
      const hw = NODE_W / 2 + 2;
      const hh = NODE_H / 2 + 2;
      const sx = dx !== 0 ? hw / Math.abs(dx) : Infinity;
      const sy = dy !== 0 ? hh / Math.abs(dy) : Infinity;
      const t = Math.min(sx, sy);
      return { x: center.x + dx * t, y: center.y + dy * t };
    }
  }

  global.SongKeyGraphCanvas = GraphCanvas;
})(window);
