import { createRoot } from 'react-dom/client';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  addEdge,
  applyEdgeChanges,
  applyNodeChanges,
  Background,
  Controls,
  Handle,
  MiniMap,
  Position,
  ReactFlow,
  reconnectEdge,
  type Connection,
  type Edge,
  type Node,
  type NodeProps,
  type OnConnect,
  type OnEdgesChange,
  type OnNodesChange,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import './styles.css';

type WorkflowNode = Record<string, unknown> & { id: string; kind: string };
type WorkflowEdge = Record<string, unknown> & { from: string; to: string; when: string };
type WorkflowDraft = Record<string, unknown> & {
  schema_version: number;
  start: string;
  nodes: WorkflowNode[];
  edges: WorkflowEdge[];
  steps?: unknown[];
  model?: Record<string, unknown> | null;
};
type CanvasNode = Node<{ label: string; kind: string; prompt: string }>;
type CanvasEdge = Edge<{ when: string }>;
type Mode = 'graph' | 'json';

const kinds = ['plan', 'split', 'agent', 'command', 'step_end', 'finish'];
const whenValues = ['next', 'more_steps', 'done'];
const starter = `{
  "schema_version": 1,
  "start": "plan",
  "steps": ["Inspect", "Implement", "Verify"],
  "nodes": [
    {"id":"plan","kind":"plan","prompt":"Plan the requested work."},
    {"id":"split","kind":"split","prompt":"Split the work into steps."},
    {"id":"execute","kind":"agent","prompt":"Complete the current step."},
    {"id":"step_end","kind":"step_end"},
    {"id":"finish","kind":"finish"}
  ],
  "edges": [
    {"from":"plan","to":"split","when":"next"},
    {"from":"split","to":"execute","when":"next"},
    {"from":"execute","to":"step_end","when":"next"},
    {"from":"step_end","to":"execute","when":"more_steps"},
    {"from":"step_end","to":"finish","when":"done"}
  ]
}`;

function asObject(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function parseDraft(raw: string): { value: WorkflowDraft | null; error: string } {
  try {
    const value = asObject(JSON.parse(raw));
    if (!value) return { value: null, error: '根 JSON 值必须是对象。' };
    if (value.schema_version !== 1 && value.schema_version !== 2) return { value: null, error: '仅支持 schema_version 1 或 2；原始 JSON 已保留。' };
    if (!Array.isArray(value.nodes)) return { value: null, error: 'nodes 必须是数组。' };
    if (!Array.isArray(value.edges)) return { value: null, error: 'edges 必须是数组。' };
    for (const [index, item] of value.nodes.entries()) {
      const node = asObject(item);
      if (!node || typeof node.id !== 'string' || node.id === '' || typeof node.kind !== 'string') return { value: null, error: `nodes[${index}] 需要非空字符串 id 和字符串 kind 才能显示在流程图中。` };
    }
    const nodeIDs = new Set<string>();
    for (const [index, item] of value.nodes.entries()) {
      const node = item as Record<string, unknown>;
      if (nodeIDs.has(String(node.id))) return { value: null, error: `nodes[${index}].id 重复；请在 JSON 源视图中修正后再编辑图。` };
      nodeIDs.add(String(node.id));
    }
    for (const [index, item] of value.edges.entries()) {
      if (!asObject(item)) return { value: null, error: `edges[${index}] 必须是对象。` };
    }
    return { value: value as WorkflowDraft, error: '' };
  } catch (error) {
    return { value: null, error: error instanceof Error ? error.message : 'JSON 格式无效。' };
  }
}

function nodeLabel(node: WorkflowNode): string {
  return `${node.id || '（未命名）'} · ${node.kind}`;
}

function toCanvasNodes(definition: WorkflowDraft | null): CanvasNode[] {
  if (!definition) return [];
  return definition.nodes.map((item, index) => ({
    id: String(item.id),
    position: { x: 80 + (index % 3) * 250, y: 80 + Math.floor(index / 3) * 150 },
    data: {
      label: nodeLabel(item),
      kind: String(item.kind ?? 'unknown'),
      prompt: typeof item.prompt === 'string' ? item.prompt : '',
    },
    type: 'workflow',
  }));
}

function toCanvasEdges(definition: WorkflowDraft | null): CanvasEdge[] {
  if (!definition) return [];
  return definition.edges.map((item, index) => ({
    id: `edge-${index}`,
    source: String(item.from ?? ''),
    target: String(item.to ?? ''),
    label: String(item.when ?? ''),
    data: { when: String(item.when ?? 'next') },
    markerEnd: { type: 'arrowclosed' as const },
  }));
}

function WorkflowCanvasNode({ data }: NodeProps<CanvasNode>) {
  return (
    <div className={`workflow-node kind-${data.kind}`}>
      <Handle type="target" position={Position.Top} />
      <strong>{data.label}</strong>
      {data.prompt && <span>{data.prompt}</span>}
      <Handle type="source" position={Position.Bottom} />
    </div>
  );
}

const nodeTypes = { workflow: WorkflowCanvasNode };

function App() {
  const [raw, setRaw] = useState(starter);
  const [mode, setMode] = useState<Mode>('graph');
  const [selectedNode, setSelectedNode] = useState<string | null>(null);
  const [nodeIDDraft, setNodeIDDraft] = useState('');
  const [selectedEdge, setSelectedEdge] = useState<string | null>(null);
  const [diagnostic, setDiagnostic] = useState('');
  const [validation, setValidation] = useState('');
  const [validatedRaw, setValidatedRaw] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [leaseState, setLeaseState] = useState('正在登记编辑页…');
  const leaseId = useRef<string | null>(null);
  const parsed = useMemo(() => parseDraft(raw), [raw]);
  const definition = parsed.value;
  const [nodes, setNodes] = useState<CanvasNode[]>(() => toCanvasNodes(parseDraft(starter).value));
  const [edges, setEdges] = useState<CanvasEdge[]>(() => toCanvasEdges(parseDraft(starter).value));
  const selectedWorkflowNode = definition?.nodes.find((node) => node.id === selectedNode) ?? null;
  const selectedWorkflowEdge = definition?.edges.find((edge, index) =>
    `edge-${index}` === selectedEdge,
  ) ?? null;

  const replaceDraft = useCallback((update: (draft: WorkflowDraft) => WorkflowDraft) => {
    const current = parseDraft(raw).value;
    if (!current) return;
    setRaw(JSON.stringify(update(current), null, 2));
    setDiagnostic('');
    setValidation('');
    setValidatedRaw(null);
  }, [raw]);

  useEffect(() => {
    setNodeIDDraft(selectedWorkflowNode?.id ?? '');
  }, [selectedNode, selectedWorkflowNode?.id]);

  useEffect(() => {
    if (!definition) return;
    const positions = new Map(nodes.map((node) => [node.id, node.position]));
    setNodes(toCanvasNodes(definition).map((node) => ({ ...node, position: positions.get(node.id) ?? node.position })));
    setEdges(toCanvasEdges(definition));
  // The JSON document is the source of truth; preserve canvas positions while it changes.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [raw]);

  useEffect(() => {
    let active = true;
    let heartbeat: number | undefined;
    let released = false;
    const register = async () => {
      try {
        const response = await fetch('/api/v1/editor/leases', {
          method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}',
        });
        const body = await response.json() as { lease_id?: string; error?: { message?: string } };
        if (!response.ok || !body.lease_id) throw new Error(body.error?.message ?? `登记失败 (${response.status})`);
        if (!active) {
          navigator.sendBeacon(`/api/v1/editor/leases/${encodeURIComponent(body.lease_id)}/release`, new Blob(['{}'], { type: 'application/json' }));
          return;
        }
        leaseId.current = body.lease_id;
        setLeaseState('编辑页已连接');
        heartbeat = window.setInterval(async () => {
          try {
            const result = await fetch(`/api/v1/editor/leases/${encodeURIComponent(body.lease_id!)}/heartbeat`, {
              method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}',
            });
            if (!result.ok) throw new Error(`续租失败 (${result.status})`);
            if (active) setLeaseState('编辑页已连接');
          } catch (error) {
            if (active) setLeaseState(`租约续期异常：${error instanceof Error ? error.message : '连接失败'}`);
          }
        }, 5000);
      } catch (error) {
        if (active) setLeaseState(`编辑服务连接失败：${error instanceof Error ? error.message : '未知错误'}`);
      }
    };
    void register();
    const release = () => {
      if (released || !leaseId.current) return;
      released = true;
      navigator.sendBeacon(
        `/api/v1/editor/leases/${encodeURIComponent(leaseId.current)}/release`,
        new Blob(['{}'], { type: 'application/json' }),
      );
    };
    window.addEventListener('pagehide', release);
    return () => {
      active = false;
      if (heartbeat !== undefined) window.clearInterval(heartbeat);
      window.removeEventListener('pagehide', release);
    };
  }, []);

  const onNodesChange: OnNodesChange<CanvasNode> = useCallback((changes) => {
    setNodes((current) => applyNodeChanges(changes, current));
  }, []);
  const onEdgesChange: OnEdgesChange<CanvasEdge> = useCallback((changes) => {
    setEdges((current) => applyEdgeChanges(changes, current));
  }, []);
  const onConnect: OnConnect = useCallback((connection: Connection) => {
    if (!connection.source || !connection.target) return;
    setEdges((current) => addEdge({ ...connection, id: crypto.randomUUID(), label: 'next', data: { when: 'next' } }, current));
    replaceDraft((draft) => ({ ...draft, edges: [...draft.edges, { from: connection.source!, to: connection.target!, when: 'next' }] }));
  }, [replaceDraft]);
  const onReconnect = useCallback((oldEdge: CanvasEdge, connection: Connection) => {
    if (!connection.source || !connection.target) return;
    setEdges((current) => reconnectEdge(oldEdge, connection, current));
    const edgeIndex = Number(oldEdge.id.replace('edge-', ''));
    replaceDraft((draft) => ({
      ...draft,
      edges: draft.edges.map((edge, index) => index === edgeIndex
        ? { ...edge, from: connection.source!, to: connection.target! }
        : edge),
    }));
  }, [replaceDraft]);

  const commitNodeID = (id: string, next: string) => {
    const current = definition?.nodes.find((node) => node.id === id);
    if (!current || current.id === next) return;
    const previous = current.id;
    if (next === '') {
      setDiagnostic('节点 ID 不能为空，原 ID 已保留。');
      setNodeIDDraft(previous);
      return;
    }
    if (definition?.nodes.some((node) => node.id === next)) {
      setDiagnostic(`节点 ID ${next} 已存在，原 ID ${previous} 已保留。`);
      setNodeIDDraft(previous);
      return;
    }
    replaceDraft((draft) => ({
      ...draft,
      start: draft.start === previous ? next : draft.start,
      nodes: draft.nodes.map((node) => node.id === previous ? { ...node, id: next } : node),
      edges: draft.edges.map((edge) => ({ ...edge, from: edge.from === previous ? next : edge.from, to: edge.to === previous ? next : edge.to })),
    }));
    setSelectedNode(next);
    setNodeIDDraft(next);
  };

  const updateNode = (key: string, value: unknown) => {
    if (selectedNode === null) return;
    replaceDraft((draft) => ({
      ...draft,
      nodes: draft.nodes.map((node) => node.id === selectedNode ? { ...node, [key]: value } : node),
    }));
  };
  const updateEdge = (key: 'from' | 'to' | 'when', value: string) => {
    if (!selectedWorkflowEdge) return;
    const edgeIndex = Number(selectedEdge?.replace('edge-', ''));
    replaceDraft((draft) => ({
      ...draft,
      edges: draft.edges.map((edge, index) => index === edgeIndex ? { ...edge, [key]: value } : edge),
    }));
  };
  const addNode = () => {
    if (!definition) return;
    let number = 1;
    while (definition.nodes.some((node) => node.id === `agent-${number}`)) number += 1;
    const node: WorkflowNode = { id: `agent-${number}`, kind: 'agent', prompt: 'Describe this stage.' };
    replaceDraft((draft) => ({ ...draft, nodes: [...draft.nodes, node] }));
    setSelectedNode(node.id);
    setNodeIDDraft(node.id);
    setSelectedEdge(null);
  };
  const removeSelected = () => {
    if (!definition) return;
    if (selectedWorkflowNode && selectedNode !== null) {
      replaceDraft((draft) => ({
        ...draft,
        nodes: draft.nodes.filter((node) => node.id !== selectedNode),
        edges: draft.edges.filter((edge) => edge.from !== selectedNode && edge.to !== selectedNode),
      }));
      setSelectedNode(null);
    } else if (selectedWorkflowEdge) {
      const index = Number(selectedEdge?.replace('edge-', ''));
      replaceDraft((draft) => ({ ...draft, edges: draft.edges.filter((_, itemIndex) => itemIndex !== index) }));
      setSelectedEdge(null);
    }
  };
  const applyJson = (text: string) => {
    setRaw(text);
    setValidation('');
    setValidatedRaw(null);
    const result = parseDraft(text);
    setDiagnostic(result.error);
    if (result.value) {
      const positions = new Map(nodes.map((node) => [node.id, node.position]));
      setNodes(toCanvasNodes(result.value).map((node) => ({ ...node, position: positions.get(node.id) ?? node.position })));
      setEdges(toCanvasEdges(result.value));
    }
  };
  const changeRoot = (key: string, value: unknown) => replaceDraft((draft) => ({ ...draft, [key]: value }));
  const check = async (publish: boolean) => {
    if (!parsed.value) { setDiagnostic(parsed.error); return; }
    setBusy(true);
    setValidation('正在校验工作流…');
    setDiagnostic('');
    try {
      const response = await fetch(`/api/v1/workflows/${publish ? 'publish' : 'validate'}`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: raw,
      });
      const result = await response.json() as { workflow_version?: string; status?: string; error?: { code?: string; message?: string } };
      if (!response.ok) throw new Error(`${result.error?.code ?? 'request_failed'}：${result.error?.message ?? response.statusText}`);
      if (publish) {
        setValidation(`已发布 ${result.workflow_version ?? ''}。新会话将使用此版本。`);
      } else {
        setValidatedRaw(raw);
        setValidation(`校验通过：${result.workflow_version ?? ''}。活跃版本未改变；当前草稿已可发布。`);
      }
    } catch (error) {
      setDiagnostic(error instanceof Error ? error.message : '请求失败');
      setValidation('');
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="app-shell">
      <header className="topbar">
        <div><div className="eyebrow">JIG WORKFLOW STUDIO</div><h1>工作流编辑器</h1></div>
        <div className="actions">
          <span className={`lease-state ${leaseId.current ? 'connected' : ''}`}>{leaseState}</span>
          <button className="secondary" disabled={busy || !parsed.value} onMouseDown={() => {
            if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
          }} onClick={() => void check(false)}>校验</button>
          <button className="primary" disabled={busy || !parsed.value || validatedRaw !== raw} onMouseDown={() => {
            if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
          }} onClick={() => void check(true)}>发布工作流</button>
        </div>
      </header>

      <section className="notice-row">
        <span>发布只影响新建会话。已有会话继续使用绑定版本。</span>
        <span>命令节点的 argv 会在会话工作目录中执行。</span>
      </section>

      <div className="workspace">
        <section className="editor-column">
          <div className="viewbar">
            <div className="tabs" role="tablist" aria-label="编辑视图">
              <button className={mode === 'graph' ? 'active' : ''} onClick={() => setMode('graph')}>流程图</button>
              <button className={mode === 'json' ? 'active' : ''} onClick={() => setMode('json')}>JSON 源码</button>
            </div>
            <button className="secondary compact" disabled={!definition} onClick={addNode}>＋ 添加节点</button>
          </div>

          {mode === 'graph' ? (
            <div className="canvas-wrap">
              {definition ? (
                <ReactFlow<CanvasNode, CanvasEdge>
                  nodes={nodes}
                  edges={edges}
                  nodeTypes={nodeTypes}
                  onNodesChange={onNodesChange}
                  onEdgesChange={onEdgesChange}
                  onConnect={onConnect}
                  onReconnect={onReconnect}
                  onNodeClick={(_, node) => { setSelectedNode(node.id); setNodeIDDraft(node.id); setSelectedEdge(null); }}
                  onEdgeClick={(_, edge) => { setSelectedEdge(edge.id); setSelectedNode(null); }}
                  onPaneClick={() => { setSelectedEdge(null); setSelectedNode(null); }}
                  onDelete={({ nodes: removedNodes, edges: removedEdges }) => {
                    const removedNodeIDs = new Set(removedNodes.map((node) => node.id));
                    const edgeIds = new Set(removedEdges.map((edge) => Number(edge.id.replace('edge-', ''))));
                    replaceDraft((draft) => ({
                      ...draft,
                      nodes: draft.nodes.filter((node) => !removedNodeIDs.has(node.id)),
                      edges: draft.edges.filter((edge, index) => !removedNodeIDs.has(edge.from) && !removedNodeIDs.has(edge.to) && !edgeIds.has(index)),
                    }));
                  }}
                  deleteKeyCode={['Backspace', 'Delete']}
                  fitView
                  fitViewOptions={{ padding: 0.2 }}
                  minZoom={0.25}
                  maxZoom={1.6}
                  connectionLineStyle={{ stroke: '#7591a5', strokeWidth: 2 }}
                >
                  <Background color="#dce5e9" gap={22} />
                  <Controls />
                  <MiniMap pannable zoomable nodeColor={(node) => ({ plan: '#9c7452', split: '#6e8f9e', command: '#bf8a3d', finish: '#578779' }[String(node.data.kind)] ?? '#53697b')} />
                </ReactFlow>
              ) : <div className="parse-empty"><strong>无法显示流程图</strong><span>{parsed.error || diagnostic}</span><button onClick={() => setMode('json')}>修正 JSON 源码</button></div>}
            </div>
          ) : (
            <div className="json-view">
              <div className="json-toolbar"><span>当前草稿保留全部字段；图编辑不会移除未知字段。</span><div className="json-actions"><label className="file-load">从文件载入<input type="file" accept=".json,application/json,text/json" onChange={async (event) => {
                const input = event.currentTarget;
                const file = event.currentTarget.files?.[0];
                if (!file) return;
                applyJson(await file.text());
                input.value = '';
              }} /></label><button className="secondary compact" onClick={() => applyJson(starter)}>新建起始模板</button></div></div>
              <textarea aria-label="工作流 JSON 源码" spellCheck={false} value={raw} onChange={(event) => applyJson(event.target.value)} />
              {parsed.error && <div className="inline-error">JSON 解析诊断：{parsed.error}。原文已保留；修正后即可返回图视图。</div>}
            </div>
          )}
        </section>

        <aside className="inspector">
          <h2>工作流设置</h2>
          <label>Schema 版本
            <select value={String(definition?.schema_version ?? '')} disabled={!definition} onChange={(event) => changeRoot('schema_version', Number(event.target.value))}>
              <option value="1">v1 · 固定步骤</option><option value="2">v2 · 模型生成计划</option>
            </select>
          </label>
          <label>起始节点
            <select value={String(definition?.start ?? '')} disabled={!definition} onChange={(event) => changeRoot('start', event.target.value)}>
              {definition?.nodes.map((node, index) => <option key={`${node.id}-${index}`} value={String(node.id)}>{String(node.id)} · {String(node.kind)}</option>)}
            </select>
          </label>
          {definition && (definition.schema_version === 1 || Array.isArray(definition.steps)) && <label>计划步骤（每行一个标题）
            <textarea className="small-area" value={Array.isArray(definition.steps) ? definition.steps.map(String).join('\n') : ''} onChange={(event) => changeRoot('steps', event.target.value.split('\n'))} />
          </label>}
          {(definition?.schema_version === 2 || definition?.model != null) && <fieldset>
            <legend>模型配置（v2）</legend>
            <label>model<input value={String(definition?.model?.model ?? '')} onChange={(event) => changeRoot('model', { ...(definition?.model ?? {}), model: event.target.value })} /></label>
            <label>base_url<input value={String(definition?.model?.base_url ?? '')} onChange={(event) => changeRoot('model', { ...(definition?.model ?? {}), base_url: event.target.value })} /></label>
            <label>timeout_ms<input type="number" min="0" max="600000" value={String(definition?.model?.timeout_ms ?? '')} onChange={(event) => changeRoot('model', { ...(definition?.model ?? {}), timeout_ms: event.target.value === '' ? 0 : Number(event.target.value) })} /></label>
            <label>api_key_env<input value={String(definition?.model?.api_key_env ?? '')} onChange={(event) => changeRoot('model', { ...(definition?.model ?? {}), api_key_env: event.target.value })} /></label>
            <small>仅编辑环境变量名称；编辑器不会读取凭证值。</small>
          </fieldset>}

          <div className="selection-panel">
            <h2>{selectedWorkflowNode ? '节点属性' : selectedWorkflowEdge ? '连线属性' : '选择图中项目'}</h2>
            {selectedWorkflowNode && <>
              <label>节点 ID（失焦或按 Enter 提交）<input aria-label="节点 ID" value={nodeIDDraft} onChange={(event) => setNodeIDDraft(event.target.value)} onBlur={(event) => {
                if (selectedNode !== null) commitNodeID(selectedNode, event.currentTarget.value);
              }} onKeyDown={(event) => {
                if (event.key === 'Enter') {
                  event.preventDefault();
                  event.currentTarget.blur();
                }
              }} /></label>
              <label>类型<select value={selectedWorkflowNode.kind} onChange={(event) => updateNode('kind', event.target.value)}>
                {!kinds.includes(selectedWorkflowNode.kind) && <option value={selectedWorkflowNode.kind}>{selectedWorkflowNode.kind} · 未知类型</option>}
                {kinds.map((kind) => <option key={kind}>{kind}</option>)}
              </select></label>
              {['plan', 'split', 'agent', 'command'].includes(selectedWorkflowNode.kind) && <label>提示词<textarea className="small-area" value={String(selectedWorkflowNode.prompt ?? '')} onChange={(event) => updateNode('prompt', event.target.value)} /></label>}
              {selectedWorkflowNode.kind === 'command' && <>
                <label>argv（逐项编辑）<div className="argv-list">
                  {(Array.isArray(selectedWorkflowNode.argv) ? selectedWorkflowNode.argv : []).map((argument, index) => <div className="argv-row" key={index}>
                    <input aria-label={`argv 参数 ${index + 1}`} value={String(argument)} onChange={(event) => {
                      const next = [...(selectedWorkflowNode.argv as string[])];
                      next[index] = event.target.value;
                      updateNode('argv', next);
                    }} />
                    <button className="icon-button" aria-label={`删除 argv 参数 ${index + 1}`} onClick={() => updateNode('argv', (selectedWorkflowNode.argv as string[]).filter((_, itemIndex) => itemIndex !== index))}>−</button>
                  </div>)}
                  <button className="secondary compact" onClick={() => updateNode('argv', [...(Array.isArray(selectedWorkflowNode.argv) ? selectedWorkflowNode.argv as string[] : []), ''])}>＋ 添加参数</button>
                </div></label>
                <label>timeout_ms<input type="number" min="1" max="600000" value={String(selectedWorkflowNode.timeout_ms ?? 30000)} onChange={(event) => updateNode('timeout_ms', Number(event.target.value))} /></label>
                <label>on_failure<select value={String(selectedWorkflowNode.on_failure ?? 'stop')} onChange={(event) => updateNode('on_failure', event.target.value)}><option value="stop">stop</option><option value="continue">continue</option></select></label>
              </>}
              <button className="danger" onClick={removeSelected}>删除节点及相连边</button>
            </>}
            {selectedWorkflowEdge && <>
              <label>from<input value={String(selectedWorkflowEdge.from)} onChange={(event) => updateEdge('from', event.target.value)} /></label>
              <label>to<input value={String(selectedWorkflowEdge.to)} onChange={(event) => updateEdge('to', event.target.value)} /></label>
              <label>条件<select value={String(selectedWorkflowEdge.when)} onChange={(event) => updateEdge('when', event.target.value)}>{whenValues.map((value) => <option key={value}>{value}</option>)}</select></label>
              <button className="danger" onClick={removeSelected}>删除连线</button>
            </>}
            {!selectedWorkflowNode && !selectedWorkflowEdge && <p className="muted">选择一个节点或连线来编辑字段。拖动节点调整画布位置；位置只用于编辑视图，不写入工作流定义。</p>}
          </div>
        </aside>
      </div>

      <footer className="statusbar" aria-live="polite">
        {diagnostic ? <span className="error-text">{diagnostic}</span> : validation ? <span>{validation}</span> : <span>草稿仅保存在当前页面内存中。图结构可暂时不完整，发布由核心校验。</span>}
      </footer>
    </main>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
