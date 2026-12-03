import { fileURLToPath } from 'node:url';
import { join, resolve } from 'node:path';
import { mkdtempSync, rmSync } from 'node:fs';
import { spawn, execFileSync } from 'node:child_process';
import { setTimeout as delay } from 'node:timers/promises';
import { tmpdir } from 'node:os';
import net from 'node:net';

const repoRoot = resolve(fileURLToPath(new URL('../..', import.meta.url)));
const binary = process.env.JIG_BIN ?? '/tmp/jig-phase6';
const testRoot = mkdtempSync(join(tmpdir(), 'jig-phase6-'));
const db = join(testRoot, 'state.db');
const childProcesses = [];
process.on('exit', () => {
  for (const child of childProcesses) {
    if (child.exitCode === null && child.signalCode === null) child.kill('SIGTERM');
  }
  rmSync(testRoot, { recursive: true, force: true });
});
const assetPath = resolve(repoRoot, 'web/dist');
const chromiumPath = process.env.CHROMIUM_BIN ?? '/usr/bin/chromium';
const playwrightModule = process.env.PLAYWRIGHT_CORE ?? 'playwright-core';
const { chromium } = await import(playwrightModule);
const result = { browser: 'Chromium headless via Playwright', errors: [] };
let starter = '';

async function reservePort() {
  const server = net.createServer();
  await new Promise((resolvePort, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolvePort));
  const address = server.address();
  await new Promise(resolveClose => server.close(resolveClose));
  if (!address || typeof address === 'string') throw new Error('could not reserve loopback port');
  return address.port;
}
async function waitForHealth(url) {
  for (let attempt = 0; attempt < 80; attempt += 1) {
    if (await reachable(url)) return true;
    await delay(100);
  }
  return false;
}

async function launchEditor() {
  const proc = spawn(binary, ['--db', db, 'editor', '--no-browser', '--assets', assetPath], { stdio: ['ignore', 'pipe', 'pipe'] });
  childProcesses.push(proc);
  let output = '';
  const ready = new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error(`editor startup timed out: ${output}`)), 8000);
    proc.stderr.on('data', chunk => {
      output += chunk.toString();
      const match = output.match(/Jig editor: (http:\/\/127\.0\.0\.1:\d+)/);
      if (match) { clearTimeout(timeout); resolve(match[1]); }
    });
    proc.on('exit', code => { if (!output.includes('Jig editor:')) { clearTimeout(timeout); reject(new Error(`editor exited ${code}: ${output}`)); } });
  });
  return { proc, url: await ready };
}
async function reachable(url) {
  try { const response = await fetch(url, { signal: AbortSignal.timeout(300) }); return response.ok; } catch { return false; }
}
const seed = execFileSync(binary, ['--db', db, 'workflow', 'publish', resolve(repoRoot, 'examples/two-step.json')], { encoding: 'utf8' });
result.seedPublished = JSON.parse(seed).status === 'published';
const agentPort = await reservePort();
const agentProc = spawn(binary, ['--db', db, 'serve', '--listen', `127.0.0.1:${agentPort}`], { stdio: 'ignore' });
childProcesses.push(agentProc);
const agentHealth = `http://127.0.0.1:${agentPort}/healthz`;
result.agentServerStarted = await waitForHealth(agentHealth);
const oldSession = JSON.parse(execFileSync(binary, ['--db', db, 'session', 'create', '--workdir', '/tmp'], { encoding: 'utf8' }));
result.oldSessionVersion = oldSession.workflow_version;

const normal = await launchEditor();
result.normalEditorUrl = normal.url;
const browser = await chromium.launch({ headless: true, executablePath: chromiumPath, args: ['--no-sandbox', '--disable-dev-shm-usage'] });
const page = await browser.newPage();
page.on('pageerror', error => result.errors.push(error.message));
page.on('console', msg => { if (msg.type() === 'error') result.errors.push(msg.text()); });
const leases = [];
page.on('response', async response => {
  if (response.url().endsWith('/api/v1/editor/leases') && response.request().method() === 'POST' && response.ok()) {
    try { leases.push((await response.json()).lease_id); } catch {}
  }
});
await page.goto(normal.url, { waitUntil: 'domcontentloaded' });
await page.getByText('编辑页已连接').waitFor({ timeout: 6000 });
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
starter = await page.getByLabel('工作流 JSON 源码').inputValue();
await page.getByRole('button', { name: '流程图' }).click();
result.initialNodes = await page.locator('.react-flow__node').count();
await page.locator('.react-flow__node[data-id="plan"]').click();
const planIDInput = page.getByLabel('节点 ID');
await planIDInput.focus();
await page.keyboard.press('Control+A');
await page.keyboard.press('Backspace');
result.emptyIDKeepsCanvas = await page.locator('.react-flow__node[data-id="plan"]').count() === 1
  && await planIDInput.inputValue() === '';
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const emptyIDDraft = JSON.parse(await page.getByLabel('工作流 JSON 源码').inputValue());
result.emptyIDKeepsReferences = emptyIDDraft.nodes[0].id === 'plan' && emptyIDDraft.start === 'plan'
  && emptyIDDraft.edges.some(edge => edge.from === 'plan' && edge.to === 'split');
result.emptyIDRejected = (await page.locator('.error-text').innerText()).includes('不能为空');
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__node[data-id="plan"]').click();
await page.getByLabel('节点 ID').focus();
await page.keyboard.press('Control+A');
await page.keyboard.type('planner');
await page.keyboard.press('Enter');
result.enterCommitsNodeID = await page.getByLabel('节点 ID').inputValue() === 'planner';
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const retypedIDDraft = JSON.parse(await page.getByLabel('工作流 JSON 源码').inputValue());
result.retypedIDRestoresReferences = retypedIDDraft.nodes[0].id === 'planner' && retypedIDDraft.start === 'planner'
  && retypedIDDraft.edges.some(edge => edge.from === 'planner' && edge.to === 'split');
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__node[data-id="planner"]').click();
await page.getByLabel('节点 ID').fill('planner2');
await page.getByRole('button', { name: '校验' }).click();
await page.getByText(/校验通过：sha256:/).waitFor({ timeout: 6000 });
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const validateClickDraft = JSON.parse(await page.getByLabel('工作流 JSON 源码').inputValue());
result.validateClickCommitsPendingID = validateClickDraft.nodes[0].id === 'planner2' && validateClickDraft.start === 'planner2'
  && validateClickDraft.edges.some(edge => edge.from === 'planner2' && edge.to === 'split');
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__node[data-id="planner2"]').click();
await page.getByLabel('节点 ID').fill('split');
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const duplicateIDDraft = JSON.parse(await page.getByLabel('工作流 JSON 源码').inputValue());
result.duplicateIDRejected = (await page.locator('.error-text').innerText()).includes('已存在');
result.duplicateTargetPreservesValidDraft = duplicateIDDraft.nodes[0].id === 'planner2'
  && duplicateIDDraft.start === 'planner2'
  && duplicateIDDraft.edges.some(edge => edge.from === 'planner2' && edge.to === 'split');
await page.getByRole('button', { name: '新建起始模板' }).click();
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__node').filter({ hasText: 'execute · agent' }).click();
await page.getByLabel('节点 ID').fill('execute2');
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
let jsonSource = await page.getByLabel('工作流 JSON 源码').inputValue();
result.nodeRenamePersisted = jsonSource.includes('execute2') && !jsonSource.includes('"id": "execute"');
await page.getByRole('button', { name: '流程图' }).click();
await page.getByRole('button', { name: '＋ 添加节点' }).click();
await page.locator('.selection-panel label').filter({ hasText: '类型' }).locator('select').selectOption('command');
await page.locator('.argv-list button').click();
await page.locator('input[aria-label="argv 参数 1"]').fill('printf');
result.argvEditable = await page.locator('input[aria-label="argv 参数 1"]').inputValue() === 'printf';
const sourceHandle = page.locator('.react-flow__node[data-id="agent-1"] .react-flow__handle-bottom.source');
const targetHandle = page.locator('.react-flow__node[data-id="execute2"] .react-flow__handle-top.target');
const sourceBox = await sourceHandle.boundingBox();
const targetBox = await targetHandle.boundingBox();
if (sourceBox && targetBox) {
  await page.mouse.move(sourceBox.x + sourceBox.width/2, sourceBox.y + sourceBox.height/2);
  await page.mouse.down();
  await page.mouse.move(targetBox.x + targetBox.width/2, targetBox.y + targetBox.height/2, { steps: 12 });
  await page.mouse.up();
  await delay(300);
}
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
jsonSource = await page.getByLabel('工作流 JSON 源码').inputValue();
result.connectAddsEdge = jsonSource.includes('"from": "agent-1"') && jsonSource.includes('"to": "execute2"');
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__edge').last().click({ force: true });
await page.getByText('连线属性').waitFor({ timeout: 4000 });
await page.locator('.selection-panel label').filter({ hasText: 'to' }).locator('input').fill('step_end');
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
jsonSource = await page.getByLabel('工作流 JSON 源码').inputValue();
result.edgeEndpointEditable = JSON.parse(jsonSource).edges.some(edge => edge.from === 'agent-1' && edge.to === 'step_end');

const unsupported = JSON.stringify({ schema_version: 99, nodes: [], edges: [] });
await page.locator('input[type=file]').setInputFiles({ name: 'unsupported.json', mimeType: 'application/json', buffer: Buffer.from(unsupported) });
await page.locator('.inline-error').waitFor({ timeout: 4000 });
result.unsupportedFilePreserved = await page.getByLabel('工作流 JSON 源码').inputValue() === unsupported;
await page.getByRole('button', { name: '流程图' }).click();
result.unsupportedCannotEnterGraph = await page.getByText('无法显示流程图').count() === 1;
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const withUnknown = JSON.parse(starter);
withUnknown.extension_hint = { preserve: true };
withUnknown.nodes[0].future_prompt_mode = 'keep';
await page.locator('input[type=file]').setInputFiles({ name: 'workflow.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(withUnknown)) });
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__node[data-id="plan"]').click();
await page.getByLabel('提示词').fill('Edited while preserving extension fields.');
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const withUnknownAfterEdit = JSON.parse(await page.getByLabel('工作流 JSON 源码').inputValue());
result.unknownFieldsPreserved = withUnknownAfterEdit.extension_hint?.preserve === true && withUnknownAfterEdit.nodes[0].future_prompt_mode === 'keep';
const v2 = JSON.parse(starter);
v2.schema_version = 2;
delete v2.steps;
v2.model = { model: 'local-test', base_url: 'http://127.0.0.1:18127/v1', timeout_ms: 42000, api_key_env: 'JIG_TEST_KEY' };
await page.getByLabel('工作流 JSON 源码').fill(JSON.stringify(v2, null, 2));
await page.getByRole('button', { name: '流程图' }).click();
result.v2ModelFieldsEditable = await page.getByLabel('model').inputValue() === 'local-test'
  && await page.getByLabel('base_url').inputValue() === 'http://127.0.0.1:18127/v1'
  && await page.getByLabel('timeout_ms').inputValue() === '42000'
  && await page.getByLabel('api_key_env').inputValue() === 'JIG_TEST_KEY';
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
await page.getByRole('button', { name: '新建起始模板' }).click();
await page.getByRole('button', { name: '流程图' }).click();
await page.locator('.react-flow__node[data-id="plan"]').click();
const changedPrompt = `Browser acceptance variant ${Date.now()}`;
await page.getByLabel('提示词').fill(changedPrompt);
await page.getByRole('button', { name: 'JSON 源码', exact: true }).click();
const promptDraft = JSON.parse(await page.getByLabel('工作流 JSON 源码').inputValue());
result.promptEditPersisted = promptDraft.nodes.find(node => node.id === 'plan').prompt === changedPrompt;
await page.getByLabel('工作流 JSON 源码').fill((await page.getByLabel('工作流 JSON 源码').inputValue()).replace('"start": "plan"', '"start": "missing-node"'));
await page.getByRole('button', { name: '校验' }).click();
await page.locator('.error-text').waitFor({ timeout: 6000 });
result.invalidValidationRejected = await page.locator('.error-text').count() > 0;
result.publishBlockedUntilValid = await page.getByRole('button', { name: '发布工作流' }).isDisabled();
await page.getByRole('button', { name: '流程图' }).click();
await page.getByLabel('起始节点').selectOption('plan');
await page.getByRole('button', { name: '校验' }).click();
await page.getByText(/校验通过：sha256:/).waitFor({ timeout: 6000 });
result.validationAccepted = true;
result.publishEnabledAfterValidation = await page.getByRole('button', { name: '发布工作流' }).isEnabled();
await page.getByRole('button', { name: '发布工作流' }).click();
await page.getByText(/已发布 sha256:/).waitFor({ timeout: 6000 });
const published = (await page.locator('.statusbar').innerText()).match(/sha256:[0-9a-f]+/)?.[0];
result.publishedVersion = published;
const created = JSON.parse(execFileSync(binary, ['--db', db, 'session', 'create', '--workdir', '/tmp'], { encoding: 'utf8' }));
result.newSessionVersion = created.workflow_version;
result.newSessionUsesPublishedVersion = created.workflow_version === published;
result.newSessionVersionDiffersFromOld = created.workflow_version !== oldSession.workflow_version;
const oldStatus = JSON.parse(execFileSync(binary, ['--db', db, 'session', 'status', '--session', oldSession.session_id], { encoding: 'utf8' }));
result.oldSessionStillUsesOriginalVersion = oldStatus.workflow_version === oldSession.workflow_version;
result.firstPageLeaseCount = leases.length;
const page2 = await browser.newPage();
const page2Leases = [];
page2.on('response', async response => {
  if (response.url().endsWith('/api/v1/editor/leases') && response.request().method() === 'POST' && response.ok()) {
    try { page2Leases.push((await response.json()).lease_id); } catch {}
  }
});
await page2.goto(normal.url, { waitUntil: 'domcontentloaded' });
await page2.getByText('编辑页已连接').waitFor({ timeout: 6000 });
result.multiplePagesRegistered = page2Leases.length === 1;
await page.close();
await delay(400);
result.afterFirstPageClosedStillServing = await reachable(normal.url);
await page2.close();
const closeStart = Date.now();
while (Date.now() - closeStart < 4000 && await reachable(normal.url)) await delay(75);
result.activeCloseSeconds = (Date.now() - closeStart) / 1000;
result.lastPageCloseStoppedWithin2s = !await reachable(normal.url) && result.activeCloseSeconds <= 2.25;
await browser.close();

// Kill a second real Chromium process without pagehide so the lease can only expire.
const abnormal = await launchEditor();
result.abnormalEditorUrl = abnormal.url;
const cdpPort = await reservePort();
const profilePath = join(testRoot, 'chrome-profile');
const chromeProc = spawn(chromiumPath, ['--headless=new', '--no-sandbox', '--disable-dev-shm-usage', `--remote-debugging-port=${cdpPort}`, `--user-data-dir=${profilePath}`, 'about:blank'], { stdio: 'ignore' });
childProcesses.push(chromeProc);
let cdpReady = false;
for (let i = 0; i < 100; i += 1) { try { const response = await fetch(`http://127.0.0.1:${cdpPort}/json/version`); if (response.ok) { cdpReady = true; break; } } catch {} await delay(100); }
if (!cdpReady) throw new Error('Chromium CDP endpoint did not start');
const cdpBrowser = await chromium.connectOverCDP(`http://127.0.0.1:${cdpPort}`);
const context = cdpBrowser.contexts()[0];
const abnormalPage = await context.newPage();
const leaseResponses = [];
abnormalPage.on('response', async response => {
  if (response.url().endsWith('/api/v1/editor/leases') && response.request().method() === 'POST' && response.ok()) {
    try { leaseResponses.push((await response.json()).lease_id); } catch {}
  }
});
await abnormalPage.goto(abnormal.url, { waitUntil: 'domcontentloaded' });
await abnormalPage.getByText('编辑页已连接').waitFor({ timeout: 6000 });
result.abnormalPageRegistered = leaseResponses.length === 1;
const abnormalStart = Date.now();
chromeProc.kill('SIGKILL');
await new Promise(resolve => chromeProc.once('exit', resolve));
while (Date.now() - abnormalStart < 17000 && await reachable(abnormal.url)) await delay(100);
result.abnormalCloseSeconds = (Date.now() - abnormalStart) / 1000;
result.abnormalCloseWithin15s = !await reachable(abnormal.url) && result.abnormalCloseSeconds <= 15.25;
try { await cdpBrowser.close(); } catch {}
result.agentServerAfterEditorClosed = await reachable(agentHealth);
agentProc.kill('SIGTERM');
result.errors = [...new Set(result.errors)];
console.log(JSON.stringify(result, null, 2));
const required = [
  'seedPublished', 'agentServerStarted', 'emptyIDKeepsCanvas', 'emptyIDKeepsReferences', 'emptyIDRejected',
  'retypedIDRestoresReferences', 'enterCommitsNodeID', 'validateClickCommitsPendingID',
  'duplicateIDRejected', 'duplicateTargetPreservesValidDraft', 'nodeRenamePersisted', 'argvEditable', 'connectAddsEdge',
  'edgeEndpointEditable', 'unsupportedFilePreserved', 'unsupportedCannotEnterGraph',
  'unknownFieldsPreserved', 'v2ModelFieldsEditable', 'promptEditPersisted',
  'invalidValidationRejected', 'publishBlockedUntilValid', 'validationAccepted',
  'publishEnabledAfterValidation', 'newSessionUsesPublishedVersion', 'newSessionVersionDiffersFromOld',
  'oldSessionStillUsesOriginalVersion', 'multiplePagesRegistered', 'afterFirstPageClosedStillServing',
  'lastPageCloseStoppedWithin2s', 'abnormalPageRegistered', 'abnormalCloseWithin15s',
  'agentServerAfterEditorClosed',
];
const failed = required.filter(key => result[key] !== true);
if (failed.length > 0) throw new Error(`failed browser assertions: ${failed.join(', ')}`);
