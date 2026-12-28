// 部品のテスト。依存なし: node --test internal/component/component.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const c = require('./assets/component.js');

const t = c.I18N.ja;
const MB = 1024 * 1024;

function file(type, size, name) {
  return { type: type, size: size, name: name || 'image.png' };
}

test('module.exports で純粋な関数が取れ、ブラウザの部分は走らない', () => {
  assert.equal(typeof c.checkImages, 'function');
  assert.equal(typeof globalThis.Issuepost, 'undefined');
});

test('normalizeBase は前後の空白と末尾の / を落とす', () => {
  assert.equal(c.normalizeBase('/kaizen/'), '/kaizen');
  assert.equal(c.normalizeBase(' /kaizen// '), '/kaizen');
  assert.equal(c.normalizeBase('/apps/kaizen-box/'), '/apps/kaizen-box');
  assert.equal(c.normalizeBase(''), '');
  assert.equal(c.normalizeBase('/'), '');
  assert.equal(c.normalizeBase(null), '');
  assert.equal(c.normalizeBase(undefined), '');
});

test('normalizeBase は別のサイトや上の階層を指す場所を受けない', () => {
  for (const bad of [
    '//evil.example.com', '//evil.example.com/kaizen', '/\\evil.example.com', '\\\\evil.example.com',
    'https://app-one.example.com/kaizen', 'javascript:alert(1)', 'kaizen', '/kaizen/../admin',
    '/./kaizen', '/kaizen?x=1', '/kaizen#x', '/kai zen', '/%2F%2Fevil.example.com',
  ]) {
    assert.equal(c.normalizeBase(bad), '', bad);
    assert.equal(c.apiUrl(c.normalizeBase(bad), '/v1/people/me/notify'), '/v1/people/me/notify', bad);
  }
});

test('baseFromSrc は src の /v1/component.js より前を取る', () => {
  assert.equal(c.baseFromSrc('/kaizen/v1/component.js'), '/kaizen');
  assert.equal(c.baseFromSrc('/kaizen/v1/component.js?v=3'), '/kaizen');
  assert.equal(c.baseFromSrc('/v1/component.js'), '');
  assert.equal(c.baseFromSrc('/static/other.js'), '');
  assert.equal(c.baseFromSrc(null), '');
});

test('apiUrl は base とパスと問い合わせ文字列を組む', () => {
  assert.equal(c.apiUrl('/kaizen', '/v1/vocab', { lang: 'ja' }), '/kaizen/v1/vocab?lang=ja');
  assert.equal(c.apiUrl('/kaizen/', '/v1/cases', { screen_id: 'monthly sheet', open: 1 }), '/kaizen/v1/cases?screen_id=monthly%20sheet&open=1');
  assert.equal(c.apiUrl('', '/v1/people/me'), '/v1/people/me');
  assert.equal(c.apiUrl('/kaizen', 'v1/people/me'), '/kaizen/v1/people/me');
  // 空の値は付けない（台帳は知らない問い合わせ文字列を拒否するので、余計なものを送らない）
  assert.equal(c.apiUrl('/kaizen', '/v1/cases', { cursor: '', limit: null, x: undefined }), '/kaizen/v1/cases');
  assert.equal(c.apiUrl('/kaizen', '/v1/cases', { screen_id: 'a&b=c' }), '/kaizen/v1/cases?screen_id=a%26b%3Dc');
});

test('casePath は番号を 1 つの区切りとして符号化する', () => {
  assert.equal(c.casePath('app_one-12'), '/v1/cases/app_one-12');
  assert.equal(c.casePath('app_one-12', 'reads'), '/v1/cases/app_one-12/reads');
  assert.equal(c.casePath('app_one-12', 'attachments'), '/v1/cases/app_one-12/attachments');
  assert.equal(c.casePath('a/../b', 'people'), '/v1/cases/a%2F..%2Fb/people');
  assert.equal(c.apiUrl('/kaizen', c.casePath('app_one-12', 'people')), '/kaizen/v1/cases/app_one-12/people');
});

test('attachmentPath は数字の id だけを道にし、番号は符号にする', () => {
  assert.equal(c.attachmentPath('app_one-12', '11'), '/v1/cases/app_one-12/attachments/11');
  assert.equal(c.attachmentPath('app_one-12', 11), '/v1/cases/app_one-12/attachments/11');
  assert.equal(c.attachmentPath('a/../b', '3'), '/v1/cases/a%2F..%2Fb/attachments/3');
  for (const bad of ['', 'abc', '1/2', '../1', '1?x=1', '-1', '1.5', '123456789012345678901', null, undefined, {}]) {
    assert.equal(c.attachmentPath('app_one-12', bad), '', String(bad));
  }
  assert.equal(c.attachmentPath('', '1'), '');
  assert.equal(c.attachmentPath(null, '1'), '');
});

test('caseNumberFrom は中継の口が通す形の番号だけを受ける', () => {
  assert.equal(c.caseNumberFrom({ number: 'app_one-12' }), 'app_one-12');
  assert.equal(c.caseNumberFrom({ number: 'a.b-1' }), 'a.b-1');
  assert.equal(c.caseNumberFrom({ number: 'a'.repeat(110) }), 'a'.repeat(110));
  for (const bad of ['', '.', '..', '../1', 'a/b', 'a b', 'a%2Fb', '#app_one-12', 'app_one-12\n', 'a'.repeat(111), 12, null, ['app_one-12']]) {
    assert.equal(c.caseNumberFrom({ number: bad }), '', String(bad));
  }
  // 引数なしと、クリックの処理にそのまま渡されたとき（イベント）は一覧だけ
  for (const none of [undefined, null, {}, { type: 'click', target: {} }, 'app_one-12']) assert.equal(c.caseNumberFrom(none), '');
});

test('requestHeaders は身元の見出しを付けない', () => {
  for (const kind of ['json', 'multipart', 'none']) {
    const headers = c.requestHeaders(kind);
    for (const name of Object.keys(headers)) {
      assert.ok(!/^x-issuepost-/i.test(name), name);
      assert.ok(!/^(authorization|cookie)$/i.test(name), name);
    }
    assert.equal(headers.Accept, 'application/json');
  }
  assert.equal(c.requestHeaders('json')['Content-Type'], 'application/json');
  // multipart の境界はブラウザが付けるので、Content-Type を書かない
  assert.equal(c.requestHeaders('multipart')['Content-Type'], undefined);
  assert.equal(c.requestHeaders('none')['Content-Type'], undefined);
});

test('requestHeaders はどの要求にも X-Requested-With: issuepost を付ける', () => {
  for (const kind of ['json', 'multipart', 'none']) {
    assert.equal(c.requestHeaders(kind)['X-Requested-With'], 'issuepost', kind);
  }
  assert.deepEqual(c.requestHeaders('json'), {
    Accept: 'application/json',
    'X-Requested-With': 'issuepost',
    'Content-Type': 'application/json',
  });
  assert.deepEqual(c.requestHeaders('none'), { Accept: 'application/json', 'X-Requested-With': 'issuepost' });
  assert.deepEqual(c.requestHeaders('multipart'), { Accept: 'application/json', 'X-Requested-With': 'issuepost' });
});

test('requestKind は GET 以外を JSON にし、multipart は添付の口だけに許す', () => {
  // GET・HEAD は本文も Content-Type も無い
  assert.equal(c.requestKind('GET', '/v1/cases', false), 'none');
  assert.equal(c.requestKind('get', '/v1/vocab', false), 'none');
  assert.equal(c.requestKind('HEAD', '/v1/cases', false), 'none');
  // 本文の無い書き込み（reads・notify/test）も Content-Type: application/json にする
  assert.equal(c.requestKind('POST', c.casePath('app_one-12', 'reads'), false), 'json');
  assert.equal(c.requestKind('POST', '/v1/people/me/notify/test', false), 'json');
  assert.equal(c.requestKind('POST', '/v1/cases', false), 'json');
  assert.equal(c.requestKind('PATCH', c.casePath('app_one-12'), false), 'json');
  assert.equal(c.requestKind('PUT', '/v1/people/me/notify', false), 'json');
  // multipart は POST /v1/cases/{number}/attachments だけ
  assert.equal(c.requestKind('POST', c.casePath('app_one-12', 'attachments'), true), 'multipart');
  assert.equal(c.requestKind('POST', '/v1/cases', true), 'invalid');
  assert.equal(c.requestKind('POST', c.casePath('app_one-12', 'replies'), true), 'invalid');
  assert.equal(c.requestKind('PUT', c.casePath('app_one-12', 'attachments'), true), 'invalid');
  assert.equal(c.requestKind('POST', '/v1/cases/a/b/attachments', true), 'invalid');
  // 添付の口でも FormData でなければ JSON の扱い（部品は使わない）
  assert.equal(c.requestKind('POST', c.casePath('app_one-12', 'attachments'), false), 'json');
});

test('buildCasePayload は reporter_ref と tenant_ref を書かない', () => {
  const p = c.buildCasePayload(
    { kind: 'bug', title: '  保存できない  ', body: '押すと先頭に戻る' },
    { screenId: 'monthly-sheet', featureId: 'save', environment: 'staging', version: '1.4.0', url: 'https://app-one.example.com/sheets' });
  assert.deepEqual(p, {
    origin: 'human',
    kind: 'bug',
    title: '保存できない',
    body: '押すと先頭に戻る',
    place: {
      screen_id: 'monthly-sheet',
      feature_id: 'save',
      environment: 'staging',
      version: '1.4.0',
      url: 'https://app-one.example.com/sheets',
    },
  });
  assert.ok(!('reporter_ref' in p));
  assert.ok(!('tenant_ref' in p));
});

test('buildCasePayload は空の欄を送らず、くわしくが空なら件名を本文にする', () => {
  const p = c.buildCasePayload({ kind: 'request', title: '並び順を変えたい', body: '   ' }, { screenId: '', featureId: '' });
  assert.equal(p.body, '並び順を変えたい');
  assert.equal(p.place, undefined);
  const q = c.buildCasePayload({ kind: 'note', title: 'x', body: 'y' }, { screenId: 's', url: 'https://app-one.example.com/' + 'a'.repeat(1100) });
  assert.deepEqual(q.place, { screen_id: 's' });
});

// 部品が送る本文に、人を表す欄が 1 つも無いこと（取り決め 1。台帳は X-Issuepost-Person を使う）
const PERSON_FIELDS = ['actor_ref', 'author_ref', 'reporter_ref', 'tenant_ref'];
function assertNoPersonFields(body, label) {
  const json = JSON.stringify(body);
  for (const key of PERSON_FIELDS) {
    assert.ok(!json.includes('"' + key + '"'), label + ' に ' + key + ' がある: ' + json);
  }
}

test('どの本文にも actor_ref・author_ref・reporter_ref・tenant_ref が入らない', () => {
  assertNoPersonFields(c.buildCasePayload(
    { kind: 'bug', title: 'x', body: 'y', reporter_ref: 'u-1001', tenant_ref: 'tenant_a' },
    { screenId: 's', reporter_ref: 'u-1001' }), 'POST /v1/cases');
  // 呼ぶ側が人の欄を混ぜて渡しても、PATCH の本文には写らない
  const patches = [
    { status: 'done' },
    { approval_state: 'approved', note: '理由' },
    { assignee_ref: 'u-1002' },
    { assignee_ref: null },
    { status: 'done', reply: '返事です' },
    { resend: true },
    { status: 'done', actor_ref: 'u-1001', author_ref: 'u-1001', reporter_ref: 'u-1001', tenant_ref: 'tenant_a' },
  ];
  for (const ch of patches) assertNoPersonFields(c.buildPatchBody(ch), 'PATCH ' + JSON.stringify(ch));
  assertNoPersonFields(c.buildPeopleBody(), 'POST people');
});

test('buildPatchBody は決まった欄だけを写す', () => {
  assert.deepEqual(c.buildPatchBody({ status: 'done', actor_ref: 'u-1001' }), { status: 'done' });
  assert.deepEqual(c.buildPatchBody({ approval_state: 'rejected', note: '重複' }), { approval_state: 'rejected', note: '重複' });
  // 担当は変える値そのもの。null は「担当を外す」
  assert.deepEqual(c.buildPatchBody({ assignee_ref: 'u-1002' }), { assignee_ref: 'u-1002' });
  assert.deepEqual(c.buildPatchBody({ assignee_ref: null }), { assignee_ref: null });
  assert.deepEqual(c.buildPatchBody({ status: null, hold_until: '2026-12-31' }), {});
  assert.deepEqual(c.buildPatchBody(null), {});
  // 状態と返事は 1 回で送る（知らせが 1 通になる）
  assert.deepEqual(c.buildPatchBody({ status: 'done', reply: 'ありがとうございます' }), { status: 'done', reply: 'ありがとうございます' });
  assert.deepEqual(c.buildPatchBody({ resend: true }), { resend: true });
  assert.deepEqual(c.buildPatchBody({ resend: 'yes' }), {});
  assert.deepEqual(c.buildPeopleBody(), {});
});

test('checkImages は png・jpeg・webp を 1 枚 10MB・5 枚まで受ける', () => {
  const ok = c.checkImages([file('image/png', 10), file('image/jpeg', 20), file('image/webp', 30)], 0);
  assert.equal(ok.accepted.length, 3);
  assert.equal(ok.rejected.length, 0);

  const exact = c.checkImages([file('image/png', 10 * MB)], 0);
  assert.equal(exact.accepted.length, 1);

  const bad = c.checkImages([
    file('image/gif', 10),
    file('application/pdf', 10),
    file('image/png', 0),
    file('image/png', 10 * MB + 1),
    file('IMAGE/PNG', 5),
  ], 0);
  assert.deepEqual(bad.rejected.map((r) => r.reason), ['type', 'type', 'empty', 'size']);
  assert.equal(bad.accepted.length, 1); // 大文字の種類名も受ける

  const many = c.checkImages([file('image/png', 1), file('image/png', 2), file('image/png', 3)], 4);
  assert.equal(many.accepted.length, 1);
  assert.deepEqual(many.rejected.map((r) => r.reason), ['count', 'count']);

  assert.deepEqual(c.checkImages(null, 0), { accepted: [], rejected: [] });
});

test('limitsFrom は語彙に上限があれば使い、無ければ既定', () => {
  assert.equal(c.limitsFrom(null).maxFiles, 5);
  assert.equal(c.limitsFrom(null).maxFileBytes, 10 * MB);
  const lim = c.limitsFrom({ attachments: { max_files: 3, max_file_bytes: 2 * MB } });
  assert.equal(lim.maxFiles, 3);
  assert.equal(lim.maxFileBytes, 2 * MB);
  assert.equal(c.limitsFrom({ attachments: { max_files: 0, max_file_bytes: 'x' } }).maxFiles, 5);
  const small = c.checkImages([file('image/png', 3 * MB)], 0, lim);
  assert.deepEqual(small.rejected.map((r) => r.reason), ['size']);
});

test('imageRejectMessage は理由ごとに 1 文', () => {
  const msg = c.imageRejectMessage([{ reason: 'type' }, { reason: 'type' }, { reason: 'count' }], null, t);
  assert.match(msg, /2 件は png・jpeg・webp ではない/);
  assert.match(msg, /1 件は 5 枚を超える/);
  assert.equal(c.imageRejectMessage([], null, t), '');
  assert.match(c.imageRejectMessage([{ reason: 'size' }], null, t), /10MB/);
});

test('truncateTitle は文字で数え、超えたら … で切る', () => {
  assert.equal(c.truncateTitle('保存できない', 10), '保存できない');
  assert.equal(c.truncateTitle('あいうえおかきくけこ', 5), 'あいうえ…');
  assert.equal(Array.from(c.truncateTitle('あいうえおかきくけこ', 5)).length, 5);
  // サロゲートペアを途中で割らない
  const emoji = '😀😀😀😀😀😀';
  assert.equal(c.truncateTitle(emoji, 4), '😀😀😀…');
  assert.equal(c.truncateTitle('a\n  b', 10), 'a b');
  assert.equal(c.truncateTitle(null, 10), '');
  assert.equal(c.truncateTitle(undefined, 10), '');
  assert.equal(c.truncateTitle('x'.repeat(100)).length, 60);
});

test('unreadBadgeText は 0 と読めない値を空にし、100 以上を 99+ にする', () => {
  assert.equal(c.unreadBadgeText(0), '');
  assert.equal(c.unreadBadgeText(-1), '');
  assert.equal(c.unreadBadgeText(NaN), '');
  assert.equal(c.unreadBadgeText(undefined), '');
  assert.equal(c.unreadBadgeText(null), '');
  assert.equal(c.unreadBadgeText(''), '');
  assert.equal(c.unreadBadgeText('abc'), '');
  assert.equal(c.unreadBadgeText(1), '1');
  assert.equal(c.unreadBadgeText(2.7), '2');
  assert.equal(c.unreadBadgeText('3'), '3');
  assert.equal(c.unreadBadgeText(99), '99');
  assert.equal(c.unreadBadgeText(100), '99+');
});

test('errorMessage は部品の側の失敗・台帳の語・HTTP の状態の順に選ぶ', () => {
  const m = t.errors;
  assert.equal(c.errorMessage({ code: 'network', status: 0 }, t), m.network);
  assert.equal(c.errorMessage({ code: 'timeout', status: 0 }, t), m.timeout);
  assert.equal(c.errorMessage({ code: 'redirected', status: 0 }, t), m.redirected);
  assert.equal(c.errorMessage({ code: 'bad_response', status: 200 }, t), m.bad_response);
  assert.equal(c.errorMessage({ code: 'ledger_unavailable', status: 503 }, t), m.ledger_unavailable);
  assert.equal(c.errorMessage({ code: 'title_too_long', status: 400 }, t), m.title_too_long);
  assert.equal(c.errorMessage({ code: 'endpoint_not_allowed', status: 422 }, t), m.endpoint_not_allowed);
  assert.equal(c.errorMessage({ code: 'file_too_large', status: 413 }, t), m.file_too_large);
  // 添付を消せなかったときは、消せなかったことと、もう一度試せることを出す（台帳の故障と読ませない）
  assert.match(c.errorMessage({ code: 'attachment_not_removed', status: 503 }, t), /消せませんでした.*もう一度/);
  // 知らない語は状態の数字で選ぶ
  assert.equal(c.errorMessage({ code: 'something_new', status: 403 }, t), m.status403);
  assert.equal(c.errorMessage({ code: '', status: 400 }, t), m.invalid_request);
  assert.equal(c.errorMessage({ status: 401 }, t), m.status401);
  assert.equal(c.errorMessage({ status: 502 }, t), m.status5xx);
  assert.match(c.errorMessage({ status: 418 }, t), /418/);
  assert.match(c.errorMessage(null, t), /\?/);
  // 部品の中の鍵の名前を、台帳の語として受けない
  assert.equal(c.errorMessage({ code: 'generic', status: 404 }, t), m.status404);
  assert.equal(c.errorMessage({ code: '__proto__', status: 409 }, t), c.fmt(m.generic, { status: 409 }));
});

test('attachmentResultMessage は画像が送れなかった枚数を番号と一緒に出す', () => {
  assert.equal(c.attachmentResultMessage('app_one-12', 0, t), '受け付けました。番号は app_one-12 です。');
  assert.equal(c.attachmentResultMessage('app_one-12', 2, t), '番号 app_one-12 は受け付けました。画像 2 枚は送れませんでした。');
});

test('pasteDecision は文字の欄への文字の貼り付けを邪魔しない', () => {
  assert.deepEqual(c.pasteDecision({ imageCount: 0, hasText: true, targetEditable: true }), { attach: false, preventDefault: false });
  assert.deepEqual(c.pasteDecision({ imageCount: 1, hasText: true, targetEditable: true }), { attach: false, preventDefault: false });
  assert.deepEqual(c.pasteDecision({ imageCount: 1, hasText: false, targetEditable: true }), { attach: true, preventDefault: true });
  assert.deepEqual(c.pasteDecision({ imageCount: 2, hasText: true, targetEditable: false }), { attach: true, preventDefault: true });
  assert.deepEqual(c.pasteDecision(null), { attach: false, preventDefault: false });
});

test('clipboardImages と clipboardHasText は貼り付けたものを読む', () => {
  const png = file('image/png', 5);
  const data = {
    types: ['Files', 'text/html'],
    items: [
      { kind: 'string', type: 'text/html', getAsFile: () => null },
      { kind: 'file', type: 'image/png', getAsFile: () => png },
    ],
    files: [png],
  };
  assert.deepEqual(c.clipboardImages(data), [png]);
  assert.equal(c.clipboardHasText(data), false);
  assert.equal(c.clipboardHasText({ types: ['text/plain', 'Files'] }), true);
  // items が無いブラウザは files を見る
  assert.deepEqual(c.clipboardImages({ files: [png, file('text/plain', 3)] }), [png]);
  assert.deepEqual(c.clipboardImages(null), []);
});

test('isEditableTarget は文字を打てる欄だけ', () => {
  assert.equal(c.isEditableTarget({ tagName: 'TEXTAREA' }), true);
  assert.equal(c.isEditableTarget({ tagName: 'INPUT', type: 'text' }), true);
  assert.equal(c.isEditableTarget({ tagName: 'INPUT', type: 'url' }), true);
  assert.equal(c.isEditableTarget({ tagName: 'INPUT', type: 'checkbox' }), false);
  assert.equal(c.isEditableTarget({ tagName: 'INPUT', type: 'text', readOnly: true }), false);
  assert.equal(c.isEditableTarget({ tagName: 'BUTTON' }), false);
  assert.equal(c.isEditableTarget({ tagName: 'DIV', isContentEditable: true }), true);
  assert.equal(c.isEditableTarget(null), false);
});

test('notifyStateText は知らせの結果を言葉にする。欄が無ければ空', () => {
  const at = '2026-12-04T05:40:33Z';
  assert.equal(c.notifyStateText({ notify: { state: 'sent', at } }, t, false), '送信済み');
  assert.equal(c.notifyStateText({ notify: { state: 'failed', at } }, t, false), '送れず');
  assert.equal(c.notifyStateText({ notify: { state: 'not_attempted', at } }, t, false), '未送信');
  assert.equal(c.notifyStateText({ notify: { state: 'sent', at } }, t, true), '送信済み（' + c.formatDateTime(at) + '）');
  assert.equal(c.notifyStateText({ notify: { state: 'other', at } }, t, false), 'other');
  assert.equal(c.notifyStateText({}, t, true), '');
  assert.equal(c.notifyStateText(null, t, true), '');
});

test('roleActions は operate・approve・assign から操作を決める', () => {
  assert.deepEqual(c.roleActions(['operate']), { answer: true, notify: true, approval: false, assign: false });
  assert.deepEqual(c.roleActions(['approve', 'assign']), { answer: false, notify: false, approval: true, assign: true });
  assert.deepEqual(c.roleActions([]), { answer: false, notify: false, approval: false, assign: false });
  assert.deepEqual(c.roleActions(null), { answer: false, notify: false, approval: false, assign: false });
  assert.deepEqual(c.roleActions('operate'), { answer: false, notify: false, approval: false, assign: false });
});

test('labelFor・waitingLabel・kindNeedsApproval は語彙を引き、無ければ識別子を出す', () => {
  const vocab = {
    kinds: [{ id: 'bug', label: '不具合', requires_approval: false }, { id: 'request', label: '要望', requires_approval: true }],
    statuses: [
      { id: 'new', label: '受け付けた', open: true, terminal: false, waiting: 'us' },
      { id: 'investigated', label: '調べた', open: true, terminal: false, waiting: 'them', waiting_label: '報告した人' },
      { id: 'done', label: '直した', open: false, terminal: true },
    ],
  };
  assert.equal(c.labelFor(vocab.statuses, 'new'), '受け付けた');
  assert.equal(c.labelFor(vocab.statuses, 'zzz'), 'zzz');
  assert.equal(c.labelFor(null, 'new'), 'new');
  assert.equal(c.labelFor(vocab.statuses, null), '');
  assert.equal(c.waitingLabel(vocab, 'new', t), t.waiting.us);
  assert.equal(c.waitingLabel(vocab, 'investigated', t), '報告した人');
  assert.equal(c.waitingLabel(vocab, 'done', t), t.none);
  assert.equal(c.waitingLabel(null, 'new', t), t.none);
  assert.equal(c.kindNeedsApproval(vocab, 'request'), true);
  assert.equal(c.kindNeedsApproval(vocab, 'bug'), false);
  assert.equal(c.kindNeedsApproval(null, 'request'), false);
});

test('一覧はまだのものと終わったものに分け、終わったものの 1 行は語彙の名前でまとめる', () => {
  const vocab = {
    statuses: [
      { id: 'new', label: '受け付けた', open: true, terminal: false, waiting: 'us' },
      { id: 'investigated', label: '調べた', open: true, terminal: false, waiting: 'them' },
      { id: 'done', label: '直した', open: false, terminal: true },
      { id: 'dropped', label: '見送った', open: false, terminal: true },
    ],
  };
  const cases = [
    { number: 'a-5', status: 'done' },
    { number: 'a-4', status: 'new' },
    { number: 'a-3', status: 'dropped' },
    { number: 'a-2', status: 'investigated' },
    { number: 'a-1', status: 'zzz' },
    null,
  ];
  const parts = c.splitByOpen(cases, vocab);
  assert.deepEqual(parts.open.map((x) => x.number), ['a-4', 'a-2', 'a-1']);
  assert.deepEqual(parts.closed.map((x) => x.number), ['a-5', 'a-3']);
  // 語彙が読めないときは、全部まだの側に置く（見落とさない）
  assert.equal(c.splitByOpen(cases, null).closed.length, 0);
  assert.equal(c.isOpenStatus(vocab, 'done'), false);
  assert.equal(c.isOpenStatus(vocab, 'zzz'), true);
  assert.equal(c.closedFoldLabel(vocab, 2, t), '直した・見送った（2 件）');
  assert.equal(c.closedFoldLabel(null, 3, t), t.closedFallback + '（3 件）');
  assert.equal(c.statusTone(vocab, 'new'), 'us');
  assert.equal(c.statusTone(vocab, 'investigated'), 'them');
  assert.equal(c.statusTone(vocab, 'done'), 'done');
  assert.equal(c.statusTone(null, 'done'), 'us');
});

test('◯日前は利用者の暦の日で数え、7 日を超えたら old を立てる', () => {
  const now = new Date(2026, 11, 2, 9, 0);
  assert.equal(c.daysSince(new Date(2026, 11, 2, 0, 5).toISOString(), now), 0);
  assert.equal(c.daysSince(new Date(2026, 11, 1, 23, 59).toISOString(), now), 1);
  assert.equal(c.daysSince(new Date(2026, 10, 24, 12, 0).toISOString(), now), 8);
  assert.equal(c.daysSince(new Date(2026, 11, 3, 1, 0).toISOString(), now), 0);
  assert.equal(c.daysSince('', now), null);
  assert.equal(c.daysSince('not a date', now), null);
  assert.deepEqual(c.agoInfo(0, t), { text: t.today, old: false });
  assert.deepEqual(c.agoInfo(7, t), { text: '7 日前', old: false });
  assert.deepEqual(c.agoInfo(8, t), { text: '8 日前', old: true });
  assert.equal(c.agoInfo(null, t), null);
  assert.equal(c.formatMonthDay(new Date(2026, 0, 5, 10, 0).toISOString()), '01/05');
  assert.equal(c.formatMonthDay('x'), '');
});

test('担当で絞る: 全部・自分・まだ誰も・その人', () => {
  const cases = [
    { number: 'a-1', assignee_ref: 'p-2' },
    { number: 'a-2', assignee_ref: null },
    { number: 'a-3', assignee_ref: 'p-1' },
    { number: 'a-4', assignee_ref: 'p-3' },
    { number: 'a-5', assignee_ref: 'p-2' },
  ];
  assert.deepEqual(c.assigneeChoices(cases, 'p-1'), ['p-2', 'p-3']);
  assert.deepEqual(c.assigneeChoices(cases, null), ['p-1', 'p-2', 'p-3']);
  const pick = (v, me) => cases.filter((x) => c.passAssignee(x, v, me)).map((x) => x.number);
  assert.deepEqual(pick('', 'p-1'), ['a-1', 'a-2', 'a-3', 'a-4', 'a-5']);
  assert.deepEqual(pick('@me', 'p-1'), ['a-3']);
  assert.deepEqual(pick('@me', null), []);
  assert.deepEqual(pick('@none', 'p-1'), ['a-2']);
  assert.deepEqual(pick('r:p-2', 'p-1'), ['a-1', 'a-5']);
});

test('assigneeNeedsCheck は、名前の口が「引けない」と答えたときだけ確かめてもらう', () => {
  const names = { 'u-3001': '見本 三郎', 'u-3999': '', 'u-1001': '' };
  assert.equal(c.assigneeNeedsCheck('u-3001', 'u-1001', names), false);
  assert.equal(c.assigneeNeedsCheck('u-3999', 'u-1001', names), true);
  // 口が無い・失敗したときは鍵が付かない。確かめようが無いので止めない
  assert.equal(c.assigneeNeedsCheck('u-4000', 'u-1001', names), false);
  assert.equal(c.assigneeNeedsCheck('u-4000', 'u-1001', {}), false);
  assert.equal(c.assigneeNeedsCheck('u-1001', 'u-1001', names), false);
  assert.equal(c.assigneeNeedsCheck('toString', 'u-1001', names), false);
});

test('人の欄は 自分 → 名前 → 識別子 の順で出し、空なら決めた文字', () => {
  const names = { 'u-2002': '見本 二郎', 'u-3003': '' };
  assert.equal(c.personLabel('u-1001', names, 'u-1001', t, '—'), t.me);
  assert.equal(c.personLabel('u-2002', names, 'u-1001', t, '—'), '見本 二郎');
  assert.equal(c.personLabel('u-3003', names, 'u-1001', t, '—'), 'u-3003');
  assert.equal(c.personLabel('u-4004', null, null, t, '—'), 'u-4004');
  assert.equal(c.personLabel('', names, 'u-1001', t, 'まだ'), 'まだ');
  assert.equal(c.personLabel(null, names, 'u-1001', t, 'まだ'), 'まだ');
  assert.equal(c.personLabel('toString', {}, null, t, '—'), 'toString');
});

test('名前を引く識別子は 報告した人・担当・返事を書いた人 から、引いたものを除いて集める', () => {
  const cases = [
    { reporter_ref: 'u-1001', assignee_ref: 'u-3001', replies: [{ author_ref: 'u-3001' }, { author_ref: 'u-5005' }, null] },
    { reporter_ref: 'u-2002', assignee_ref: null },
    { reporter_ref: '', assignee_ref: 'x'.repeat(200) },
    null,
  ];
  assert.deepEqual(c.refsToName(cases, {}), ['u-1001', 'u-3001', 'u-5005', 'u-2002']);
  assert.deepEqual(c.refsToName(cases, { 'u-1001': '見本', 'u-2002': '' }), ['u-3001', 'u-5005']);
  assert.equal(c.NAME_REFS_MAX, 200);
});

test('notifyTestMessage と deliveryLabel は結果の語を言葉にする', () => {
  assert.equal(c.notifyTestMessage('ok', t), t.testResults.ok);
  assert.equal(c.notifyTestMessage('not_allowed', t), t.testResults.not_allowed);
  assert.match(c.notifyTestMessage('weird', t), /weird/);
  assert.match(c.notifyTestMessage('unknown', t), /unknown/);
  assert.equal(c.deliveryLabel('no_route', t), t.deliveryStatus.no_route);
  assert.equal(c.deliveryLabel('other', t), 'other');
});

test('isMine・looksLikeHttpsUrl・formatDateTime・formatBytes', () => {
  assert.equal(c.isMine({ reporter_ref: 'u-1001' }, 'u-1001'), true);
  assert.equal(c.isMine({ reporter_ref: 'u-1002' }, 'u-1001'), false);
  assert.equal(c.isMine({ reporter_ref: '' }, ''), false);
  assert.equal(c.looksLikeHttpsUrl('https://chat.example.com/api/webhook/room'), true);
  assert.equal(c.looksLikeHttpsUrl(' https://chat.example.com/x '), true);
  assert.equal(c.looksLikeHttpsUrl('http://chat.example.com/x'), false);
  assert.equal(c.looksLikeHttpsUrl('https:// space'), false);
  assert.equal(c.looksLikeHttpsUrl(''), false);
  assert.match(c.formatDateTime('2026-12-02T01:23:45Z'), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
  assert.equal(c.formatDateTime('not a date'), '');
  assert.equal(c.formatDateTime(null), '');
  assert.equal(c.formatBytes(512), '512 B');
  assert.equal(c.formatBytes(2048), '2 KB');
  assert.equal(c.formatBytes(1.5 * MB), '1.5 MB');
  assert.equal(c.formatBytes(-1), '');
});

test('draftKey は画面 ID ごとに書きかけを分ける', () => {
  assert.notEqual(c.draftKey('monthly-sheet'), c.draftKey('settings'));
  assert.equal(c.draftKey('monthly-sheet'), c.draftKey('monthly-sheet'));
  // 画面 ID の無い窓どうしは 1 つを分け合う
  assert.equal(c.draftKey(''), c.draftKey(undefined));
  assert.equal(c.draftKey(null), c.draftKey(''));
  assert.notEqual(c.draftKey(''), c.draftKey('monthly-sheet'));
});

test('viewerKey は人と顧客の組で見分け、人が分からなければ空', () => {
  const key = c.viewerKey({ person: 'u-1001', tenant: 'tenant_a' });
  assert.equal(key, c.viewerKey({ person: 'u-1001', tenant: 'tenant_a', roles: ['operate'] }));
  assert.notEqual(key, c.viewerKey({ person: 'u-2002', tenant: 'tenant_a' }));
  // 同じ識別子でも、顧客が違えば別の人かもしれない
  assert.notEqual(key, c.viewerKey({ person: 'u-1001', tenant: 'tenant_b' }));
  assert.notEqual(key, c.viewerKey({ person: 'u-1001' }));
  assert.notEqual(c.viewerKey({ person: 'a', tenant: 'b,c' }), c.viewerKey({ person: 'a,b', tenant: 'c' }));
  for (const none of [null, undefined, {}, { person: '' }, { person: 1 }, { tenant: 'tenant_a' }]) assert.equal(c.viewerKey(none), '');
});

test('書きかけは書いた本人にだけ戻し、別の人の分もだれのか分からない分も捨てない', () => {
  const a = { owner: 'A', title: 'a' };
  const b = { owner: 'B', title: 'b' };
  const x = { owner: '', title: 'x' };
  let list = c.putDraft(undefined, a);
  assert.deepEqual(c.pickDraft(list, 'A'), { own: a, doubtful: null });
  // 別の人には出さない。元の人が戻れば出る
  assert.deepEqual(c.pickDraft(list, 'B'), { own: null, doubtful: null });
  list = c.putDraft(list, b);
  assert.deepEqual(c.pickDraft(list, 'A').own, a);
  assert.deepEqual(c.pickDraft(list, 'B').own, b);
  // 同じ人の分は新しいほうから出し、前の分も残す
  const a2 = { owner: 'A', title: 'a2' };
  list = c.putDraft(list, a2);
  assert.equal(list.length, 3);
  assert.equal(c.pickDraft(list, 'A').own, a2);
  // だれのか分からない分は、置きかえも、本人の分としても扱わない
  list = c.putDraft(c.putDraft(list, x), { owner: '', title: 'y' });
  assert.equal(list.length, 5);
  assert.deepEqual(c.pickDraft([x], 'A'), { own: null, doubtful: x });
  assert.deepEqual(c.pickDraft([x, a], ''), { own: null, doubtful: x });
  assert.deepEqual(c.pickDraft([], 'A'), { own: null, doubtful: null });
});

test('残したまま新しく書いた分の持ち主があとで分かっても、同じ人の前の分を消さない', () => {
  const old = { owner: 'A', title: '前の長い文', files: [file('image/png', 5)] };
  const other = { owner: 'B', title: 'ほかの人の文' };
  const fresh = { owner: '', title: '新しい文' };
  const list = c.putDraft(c.putDraft(c.putDraft([], old), other), fresh);
  // 人が分からないままなら、持ち主を決めない
  c.settleDraft(list, fresh, '');
  assert.equal(fresh.owner, '');
  c.settleDraft(list, fresh, 'A');
  assert.deepEqual(list, [old, other, fresh]);
  // 新しい分から戻し、取り出したあとに前の分が画像ごと出る。ほかの人の分には触らない
  assert.equal(c.pickDraft(list, 'A').own, fresh);
  assert.equal(c.pickDraft(list.filter((x) => x !== fresh), 'A').own, old);
  assert.equal(old.files.length, 1);
  assert.equal(c.pickDraft(list, 'B').own, other);
  // もう取り出した分の持ち主は決めない
  const taken = { owner: '', title: '戻した分' };
  c.settleDraft(list, taken, 'A');
  assert.equal(taken.owner, '');
});

test('isDraftEmpty は書いた文・機能・画像のどれも無いときだけ空', () => {
  assert.equal(c.isDraftEmpty(null), true);
  assert.equal(c.isDraftEmpty({ kind: 'bug', title: '', body: '  ', feature: '', files: [] }), true);
  assert.equal(c.isDraftEmpty({ kind: 'bug', title: '保存できない', body: '', files: [] }), false);
  assert.equal(c.isDraftEmpty({ kind: 'bug', title: '', body: '押すと戻る', files: [] }), false);
  assert.equal(c.isDraftEmpty({ kind: 'bug', title: '', body: '', feature: 'save', files: [] }), false);
  assert.equal(c.isDraftEmpty({ kind: 'bug', title: '', body: '', files: [file('image/png', 5)] }), false);
});

test('draftActionOnClose は受け付けられたときと「やめる」だけ書きかけを捨てる', () => {
  assert.equal(c.draftActionOnClose('cancel', false), 'discard');
  assert.equal(c.draftActionOnClose(undefined, true), 'discard');
  assert.equal(c.draftActionOnClose('cancel', true), 'discard');
  // ×・Escape・別の窓を開いた・送れなかったあとに閉じた
  assert.equal(c.draftActionOnClose(undefined, false), 'keep');
  assert.equal(c.draftActionOnClose('escape', false), 'keep');
  assert.equal(c.draftActionOnClose('', false), 'keep');
});

test('前の書きかけを確かめているあいだは、どう閉じても触らず、画像も受けない', () => {
  for (const reason of ['cancel', 'escape', '', undefined]) assert.equal(c.draftActionOnClose(reason, false, true), 'leave');
  assert.equal(c.draftActionOnClose('cancel', false, false), 'discard');
  assert.equal(c.imagesLocked({ busy: false, sent: false, checking: false }), false);
  assert.equal(c.imagesLocked({ busy: false, sent: false, checking: true }), true);
  assert.equal(c.imagesLocked({ busy: true, sent: false, checking: false }), true);
  assert.equal(c.imagesLocked({ busy: false, sent: true, checking: false }), true);
});

test('restorableChoice は今の選択肢にある値だけを戻す', () => {
  assert.equal(c.restorableChoice('request', ['bug', 'request']), 'request');
  assert.equal(c.restorableChoice('gone', ['bug', 'request']), '');
  assert.equal(c.restorableChoice('', ['bug']), '');
  assert.equal(c.restorableChoice(undefined, ['bug']), '');
  assert.equal(c.restorableChoice('bug', null), '');
});

test('choiceGone は、前に選んだ値が一覧から無くなったときだけ', () => {
  assert.equal(c.choiceGone('request', ['bug', 'question']), true);
  assert.equal(c.choiceGone('bug', ['bug', 'question']), false);
  // 選んでいなかったものは、選び直させない
  for (const none of ['', undefined, null]) assert.equal(c.choiceGone(none, ['bug']), false);
});

test('hasReplyDraft は、いま見ている人の分だけを数える', () => {
  const a = c.viewerKey({ person: 'u-1001', tenant: 'tenant_a' });
  const b = c.viewerKey({ person: 'u-2002', tenant: 'tenant_a' });
  const keys = new Map([[JSON.stringify([a, 'app_one-1']), '書きかけ']]).keys();
  assert.equal(c.hasReplyDraft(keys, b), false);
  assert.equal(c.hasReplyDraft([JSON.stringify([a, 'app_one-1'])], a), true);
  assert.equal(c.hasReplyDraft([JSON.stringify(['', 'app_one-1'])], ''), false);
  assert.equal(c.hasReplyDraft([], a), false);
});

test('失敗の文は、書きかけの消える操作（画面の開き直し）を勧めない', () => {
  const walk = (obj, path) => Object.keys(obj).forEach((key) => {
    if (typeof obj[key] === 'object') walk(obj[key], path + key + '.');
    else assert.ok(!obj[key].includes('画面を開き直'), path + key + ': ' + obj[key]);
  });
  walk(t, '');
  for (const code of ['unknown_kind', 'unknown_category', 'unknown_status', 'unknown_approval_state']) assert.ok(t.errors[code].includes('×'), code);
  for (const code of ['redirected', 'status401']) assert.ok(t.errors[code].includes('別のタブでログイン'), code);
});

test('notifyFailedText は notify_failed が 1 以上のときだけ 1 行を返す', () => {
  assert.equal(c.notifyFailedText({ notify_failed: 2 }, t), 'この案件の知らせを送れなかったことがあります（2 件）');
  assert.equal(c.notifyFailedText({ notify_failed: 1 }, t), 'この案件の知らせを送れなかったことがあります（1 件）');
  assert.equal(c.notifyFailedText({ notify_failed: '3' }, t), 'この案件の知らせを送れなかったことがあります（3 件）');
  assert.equal(c.notifyFailedText({ notify_failed: 0 }, t), '');
  assert.equal(c.notifyFailedText({}, t), '');
  assert.equal(c.notifyFailedText({ notify_failed: null }, t), '');
  assert.equal(c.notifyFailedText({ notify_failed: -1 }, t), '');
  assert.equal(c.notifyFailedText({ notify_failed: true }, t), '');
  assert.equal(c.notifyFailedText({ notify_failed: 'x' }, t), '');
  assert.equal(c.notifyFailedText(null, t), '');
});

test('fmt は知らない名前を残す', () => {
  assert.equal(c.fmt('{a}-{b}', { a: 1 }), '1-{b}');
});

test('I18N.ja の文言はすべて空でない文字列', () => {
  const walk = (obj, path) => {
    for (const key of Object.keys(obj)) {
      const v = obj[key];
      if (v && typeof v === 'object') walk(v, path + key + '.');
      else assert.ok(typeof v === 'string' && v.length > 0, path + key);
    }
  };
  walk(t, '');
});

test('報告の窓の見出しに、これまでの一覧へ移る文言がある（送る前にも一覧を開ける）', () => {
  assert.equal(typeof t.headList, 'string');
  assert.ok(t.headList.includes('一覧'));
  assert.notEqual(t.headList, t.openList);
});

test('buildCasePayload は選んだ区分だけを送り、無ければ欄を付けない', () => {
  assert.equal(c.buildCasePayload({ kind: 'bug', title: 'a', category: 'sales' }, {}).category, 'sales');
  assert.equal('category' in c.buildCasePayload({ kind: 'bug', title: 'a', category: '' }, {}), false);
  assert.equal('category' in c.buildCasePayload({ kind: 'bug', title: 'a' }, {}), false);
});

test('listQuery は選んだ条件と続きの位置だけを送る', () => {
  assert.deepEqual(c.listQuery({ environment: '', category: '' }, ''), {});
  assert.deepEqual(c.listQuery({ environment: 'staging', category: 'sales' }, '12'), { environment: 'staging', category: 'sales', cursor: '12' });
  assert.deepEqual(c.listQuery(null, null), {});
});

test('sameScreenQuery は環境を見分ける台帳でだけ、環境で絞る', () => {
  const vocab = { environments: [{ id: 'production', label: '本番' }, { id: 'staging', label: '検証' }] };
  assert.deepEqual(c.sameScreenQuery('s1', 'staging', vocab), { screen_id: 's1', open: 1, environment: 'staging' });
  assert.deepEqual(c.sameScreenQuery('s1', 'unknown', vocab), { screen_id: 's1', open: 1 });
  assert.deepEqual(c.sameScreenQuery('s1', 'staging', { environments: [] }), { screen_id: 's1', open: 1 });
  assert.deepEqual(c.sameScreenQuery('s1', 'staging', null), { screen_id: 's1', open: 1 });
});

test('vocabChoices は欄の無い前の版の台帳でも壊れない', () => {
  assert.deepEqual(c.vocabChoices(undefined), []);
  assert.deepEqual(c.vocabChoices([null, { id: '' }, { id: 'a' }, { id: 'b', label: 'B' }]), [{ id: 'a', label: 'a' }, { id: 'b', label: 'B' }]);
});

// ---- 種別を受け取った側が付けるアプリ（語彙に intake_kind がある） ----

const TRIAGE = {
  intake_kind: 'unsorted',
  kinds: [
    { id: 'unsorted', label: '未分類', requires_approval: false },
    { id: 'bug', label: '不具合', requires_approval: false },
    { id: 'request', label: '要望', requires_approval: true },
  ],
};

test('intakeKind は語彙の一覧にある値だけを返し、設定していないアプリでは空', () => {
  assert.equal(c.intakeKind(TRIAGE), 'unsorted');
  assert.equal(c.intakeKind({ kinds: TRIAGE.kinds }), '');
  assert.equal(c.intakeKind({ kinds: TRIAGE.kinds, intake_kind: 'zzz' }), '');
  assert.equal(c.intakeKind({ kinds: TRIAGE.kinds, intake_kind: 1 }), '');
  assert.equal(c.intakeKind({ intake_kind: 'unsorted' }), '');
  assert.equal(c.intakeKind(null), '');
});

test('canChangeKind は受け取った側だけ。承認の要る種別から外せるのは承認できる人だけ', () => {
  const operate = c.roleActions(['operate']);
  const both = c.roleActions(['operate', 'approve']);
  assert.equal(c.canChangeKind(TRIAGE, operate, 'unsorted'), true);
  assert.equal(c.canChangeKind(TRIAGE, operate, 'bug'), true);
  assert.equal(c.canChangeKind(TRIAGE, operate, 'request'), false);
  assert.equal(c.canChangeKind(TRIAGE, both, 'request'), true);
  assert.equal(c.canChangeKind(TRIAGE, c.roleActions(['approve', 'assign']), 'unsorted'), false);
  assert.equal(c.canChangeKind(TRIAGE, c.roleActions([]), 'unsorted'), false);
  assert.equal(c.canChangeKind(TRIAGE, null, 'unsorted'), false);
  // 設定していないアプリの窓は変えない
  assert.equal(c.canChangeKind({ kinds: TRIAGE.kinds }, both, 'bug'), false);
});

test('buildPatchBody は種別と区分を写し、文字でない値は入れない', () => {
  assert.deepEqual(c.buildPatchBody({ kind: 'bug', category: 'sales', actor_ref: 'u-1' }), { kind: 'bug', category: 'sales' });
  assert.deepEqual(c.buildPatchBody({ kind: null, category: null }), {});
});

test('listQuery は種別でも絞れる', () => {
  assert.deepEqual(c.listQuery({ environment: '', category: '', kind: 'unsorted' }, ''), { kind: 'unsorted' });
  assert.deepEqual(c.listQuery({ kind: '' }, ''), {});
});

test('choicesWith は今の値が一覧に無いときだけ先頭に足す', () => {
  const list = [{ id: 'bug', label: '不具合' }];
  assert.deepEqual(c.choicesWith(list, 'bug'), list);
  assert.deepEqual(c.choicesWith(list, 'note'), [{ id: 'note', label: 'note' }, { id: 'bug', label: '不具合' }]);
  assert.deepEqual(c.choicesWith(list, 'note', 'メモ')[0], { id: 'note', label: 'メモ' });
  // 値の無い案件（区分を足す前に入ったもの）は、空のまま選んだ姿にする
  assert.deepEqual(c.choicesWith(list, '', '—'), [{ id: '', label: '—' }, { id: 'bug', label: '不具合' }]);
  assert.deepEqual(c.choicesWith(undefined, 'bug'), [{ id: 'bug', label: 'bug' }]);
});

test('台帳が返す種別・役割のエラーに言葉がある', () => {
  assert.equal(c.errorMessage({ status: 403, code: 'role_required' }, t), t.errors.role_required);
  assert.equal(c.errorMessage({ status: 400, code: 'unknown_category' }, t), t.errors.unknown_category);
});

test('このアプリで選べない種別も、言葉で見せて承認の要否を引ける', () => {
  const vocab = { kinds: [{ id: 'bug', label: '不具合' }], other_kinds: [{ id: 'request', label: '要望', requires_approval: true }] };
  assert.equal(c.labelFor(c.knownKinds(vocab), 'request'), '要望');
  assert.equal(c.kindNeedsApproval(vocab, 'request'), true);
  assert.equal(c.kindNeedsApproval(vocab, 'bug'), false);
  assert.deepEqual(c.knownKinds({ kinds: vocab.kinds }), vocab.kinds);
  assert.deepEqual(c.knownKinds(null), []);
});

test('承認のお願いの結果は、台帳が返したときだけ言葉にする', () => {
  assert.equal(c.askStateText({ approval_notify: { state: 'sent', at: '' } }, t), t.askStates.sent);
  assert.equal(c.askStateText({ approval_notify: { state: 'failed' } }, t), t.askStates.failed);
  assert.equal(c.askStateText({}, t), '');
  assert.equal(c.askStateText({ approval_notify: 'x' }, t), '');
  assert.equal(c.askStateText(null, t), '');
  assert.deepEqual(c.buildPatchBody({ resend_approval: true }), { resend_approval: true });
  assert.deepEqual(c.buildPatchBody({ resend_approval: 'true' }), {});
});

test('変える欄について、画面に出ていた値を expected で送る', () => {
  const kase = { number: 'app_one-1', kind: 'unsorted', status: 'new', approval_state: 'not_required', assignee_ref: null, reporter_ref: 'u-1001' };
  const body = (item, ch) => c.buildPatchBody(Object.assign({}, ch, { expected: c.expectedFor(item, ch) }));
  assert.deepEqual(body(kase, { status: 'done', reply: '直りました' }), { status: 'done', reply: '直りました', expected: { status: 'new' } });
  // 種別は承認を連れて動かすので、承認も見る。区分の無い案件は空文字
  assert.deepEqual(body(kase, { kind: 'bug', category: 'sales' }), { kind: 'bug', category: 'sales', expected: { kind: 'unsorted', approval_state: 'not_required', category: '' } });
  assert.deepEqual(body(kase, { approval_state: 'approved', note: 'x' }).expected, { approval_state: 'not_required' });
  // 担当なしは null（台帳が欄を返さないときも）
  assert.deepEqual(body(kase, { assignee_ref: 'u-1' }).expected, { assignee_ref: null });
  assert.deepEqual(body({ status: 'new' }, { assignee_ref: 'u-1' }).expected, { assignee_ref: null });
  assert.deepEqual(body({ assignee_ref: 'u-2' }, { assignee_ref: null }), { assignee_ref: null, expected: { assignee_ref: 'u-2' } });
  // 返事だけ・送り直しには付けない
  assert.deepEqual(body(kase, { reply: '返事' }), { reply: '返事' });
  assert.deepEqual(body(kase, { resend: true }), { resend: true });
  // 決まった 5 欄だけ
  assert.deepEqual(c.buildPatchBody({ status: 'done', expected: { status: 'new', actor_ref: 'u-1', reporter_ref: 'u-1', title: 'x' } }), { status: 'done', expected: { status: 'new' } });
  assertNoPersonFields(c.buildPatchBody({ status: 'done', expected: kase }), 'expected');
  assert.deepEqual(c.buildPatchBody({ status: 'done', expected: {} }), { status: 'done' });
  assert.equal(c.errorMessage({ status: 409, code: 'case_changed' }, t), t.errors.case_changed);
});

test('承認の理由は、台帳が返した文字だけを出す', () => {
  assert.equal(c.approvalReasonText({ approval_reason: ' 設定でできます。\n<b>名前順</b> ' }), '設定でできます。\n<b>名前順</b>');
  for (const bad of [{}, null, undefined, { approval_reason: '' }, { approval_reason: '  ' }, { approval_reason: 1 }, { approval_reason: null }]) {
    assert.equal(c.approvalReasonText(bad), '');
  }
  // 書く人に、報告した人からも見えることを伝える
  assert.ok(t.approvalNote.includes('報告した人にも見えます'));
});

test('続きが残っているあいだは「ありません」と言い切らない', () => {
  assert.equal(c.emptyListText('open', false, t), 'まだ終わっていない案件はありません。');
  assert.equal(c.emptyListText('list', false, t), '案件はありません。');
  assert.equal(c.emptyListText('mine', false, t), '読み込んだ中に、自分の報告はありません。');
  for (const kind of ['open', 'list', 'mine']) {
    const s = c.emptyListText(kind, true, t);
    assert.ok(s.startsWith('読み込んだ中に') && s.includes(t.loadMore), kind + ': ' + s);
  }
});

test('unreadOutside は、表に出していない未読を新しい番号から並べる', () => {
  const rows = [{ number: 'app_one-15', assignee_ref: 'u-3001' }, { number: 'app_one-14' }, { number: 'app_one-9', assignee_ref: 'u-3001' }];
  const unread = new Set(['app_one-2', 'app_one-15', 'app_one-14', 'app_one-10']);
  assert.deepEqual(c.unreadOutside(unread, rows), ['app_one-10', 'app_one-2']);
  // 担当で絞って隠れた未読も「出ていない未読」に入る（読み込んだ案件ではなく、表に出している案件と比べる）
  const shown = rows.filter((x) => c.passAssignee(x, '@me', 'u-3001'));
  assert.deepEqual(c.unreadOutside(unread, shown), ['app_one-14', 'app_one-10', 'app_one-2']);
  assert.deepEqual(c.unreadOutside(unread, []), ['app_one-15', 'app_one-14', 'app_one-10', 'app_one-2']);
  assert.deepEqual(c.unreadOutside(new Set(), rows), []);
  assert.deepEqual(c.unreadOutside(null, null), []);
});

test('届いたかどうか分からない失敗を、送れなかったことと分ける', () => {
  // 通信が途中で切れたとき（network）も、台帳には保存されていることがある
  for (const code of ['network', 'timeout', 'bad_response', 'ledger_timeout', 'ledger_unreachable']) {
    assert.equal(c.outcomeUnknown({ ok: false, status: 0, code: code }), true, code);
  }
  // 前段が返す、語の無い 502 と 504
  for (const status of [502, 504]) assert.equal(c.outcomeUnknown({ ok: false, status: status, code: '' }), true, String(status));
  for (const [status, code] of [[503, 'ledger_unavailable'], [503, ''], [500, ''], [400, 'invalid_request'], [409, 'case_changed'], [401, ''], [413, ''], [0, 'redirected'], [302, 'redirected']]) {
    assert.equal(c.outcomeUnknown({ ok: false, status: status, code: code }), false, status + ' ' + code);
  }
  assert.equal(c.outcomeUnknown({ ok: true, code: '' }), false);
  assert.equal(c.outcomeUnknown(null), false);
});

test('replyLanded は、本人の同じ文の返事が増えたときだけ「入っていた」とする', () => {
  const r = (who, body) => ({ author_ref: who, body: body });
  const before = { status: 'new', replies: [r('u-3001', '直しました'), r('u-1001', '確認します')] };
  const after = (...added) => ({ status: 'done', replies: before.replies.concat(added) });
  const sent = { status: 'done', reply: '直しました' };
  assert.equal(c.replyLanded(before, after(r('u-3001', '直しました')), sent, 'u-3001'), true);
  // 前からある同じ文・別の人の同じ文・違う文は数えない
  assert.equal(c.replyLanded(before, after(), sent, 'u-3001'), false);
  assert.equal(c.replyLanded(before, after(r('u-1001', '直しました')), sent, 'u-3001'), false);
  assert.equal(c.replyLanded(before, after(r('u-3001', '直しました。')), sent, 'u-3001'), false);
  // 状態だけを送ったとき
  assert.equal(c.replyLanded(before, { status: 'done' }, { status: 'done' }, 'u-3001'), true);
  assert.equal(c.replyLanded(before, { status: 'new' }, { status: 'done' }, 'u-3001'), false);
  // だれが見ているか分からない・読み直せていないなら、入っていたと言わない
  assert.equal(c.replyLanded(before, after(r('', '直しました')), sent, ''), false);
  assert.equal(c.replyLanded(before, { status: 'done' }, { status: 'done' }, ''), false);
  assert.equal(c.replyLanded(before, null, sent, 'u-3001'), false);
});

test('unsentStatus は、入っていなかった状態を、ほかの人が変えていないときだけ戻す', () => {
  const before = { status: 'new' };
  const sent = { status: 'done', reply: '直しました' };
  assert.equal(c.unsentStatus(before, { status: 'new' }, sent), 'keep');
  // ほかの人が別の状態にした・同じ状態にした
  assert.equal(c.unsentStatus(before, { status: 'doing' }, sent), 'moved');
  assert.equal(c.unsentStatus(before, { status: 'done' }, sent), '');
  // 状態は送っていない・読み直せていない
  assert.equal(c.unsentStatus(before, { status: 'doing' }, { reply: '直しました' }), '');
  assert.equal(c.unsentStatus(before, null, sent), '');
});

test('detailKeepable は、同じ人の読み直しが一時的に失敗したときだけ前の詳細を残す', () => {
  const a = c.viewerKey({ person: 'u-1001', tenant: 'tenant_a' });
  const b = c.viewerKey({ person: 'u-2002', tenant: 'tenant_a' });
  for (const res of [{ status: 503 }, { status: 0, code: 'network' }, { status: 0, code: 'timeout' }, { ok: true, status: 200 }]) {
    assert.equal(c.detailKeepable(a, a, res), true);
    // 見ている人を読めていなかったあとで分かった
    assert.equal(c.detailKeepable('', a, res), true);
    // 前の人の詳細を、次の人に見せない
    assert.equal(c.detailKeepable(a, b, res), false);
    assert.equal(c.detailKeepable(a, '', res), false);
  }
  for (const status of [401, 403, 404]) assert.equal(c.detailKeepable(a, a, { status: status }), false);
});

test('repliedMessage は、今回の保存より後の結果だけで文を変える', () => {
  const since = '2026-12-04T05:40:33Z';
  const later = '2026-12-04T05:40:34Z';
  const say = (state, at) => c.repliedMessage({ notify: { state: state, at: at } }, since, t);
  assert.deepEqual(say('sent', later), { text: t.repliedSent, kind: 'ok' });
  assert.deepEqual(say('sent', since), { text: t.repliedSent, kind: 'ok' });
  assert.deepEqual(say('off', later), { text: t.repliedOff, kind: 'ok' });
  assert.deepEqual(say('failed', later), { text: t.repliedMissed, kind: 'error' });
  assert.deepEqual(say('not_attempted', later), { text: t.repliedMissed, kind: 'error' });
  // 前の知らせの結果が残っているだけ・結果が 1 つも無い（送る相手がいない・知らせを止めた台帳）・読めない日時
  const plain = { text: t.replied, kind: 'ok' };
  assert.deepEqual(say('failed', '2026-12-04T05:40:32Z'), plain);
  assert.deepEqual(say('sent', ''), plain);
  assert.deepEqual(c.repliedMessage({}, since, t), plain);
  assert.deepEqual(c.repliedMessage(null, since, t), plain);
  assert.deepEqual(c.repliedMessage({ notify: { state: 'sent', at: later } }, '', t), plain);
  // 結果が出ないこともあるので、出ると約束しない。どの文も、送れたことを先に言う
  assert.ok(!t.replied.includes('届きます'));
  for (const s of [t.replied, t.repliedSent, t.repliedOff, t.repliedMissed, t.repliedSaved]) assert.ok(s.startsWith('送りました。'), s);
});

test('送れなかった画像のうち、送り直して届く見込みのあるものだけを送り直す', () => {
  const on = { attachments: { max_files: 5, max_file_bytes: 10 * MB } };
  const off = { attachments: { max_files: 0, max_file_bytes: 0 } };
  const res = (status, code) => ({ ok: false, status: status, code: code });
  for (const r of [res(413, 'file_too_large'), res(415, 'unsupported_file_type'), res(409, 'too_many_files'), res(413, '')]) {
    assert.equal(c.imageResendable(r, on), false, r.status + ' ' + r.code);
  }
  // attachments_not_configured は、置き場へ一時的に書けなかったときにも返る。設定が無いかは語彙の枚数で分かる
  const store = res(503, 'attachments_not_configured');
  assert.equal(c.imageResendable(store, on), true);
  assert.equal(c.imageResendable(store, {}), true); // 欄の無い前の版の台帳
  assert.equal(c.imageResendable(store, off), false);
  assert.equal(c.imageFailText(store, on, t), t.imageStoreFailed);
  assert.equal(c.imageFailText(store, off, t), t.errors.attachments_not_configured);
  for (const r of [res(0, 'network'), res(0, 'timeout'), res(503, 'ledger_unavailable'), res(507, 'attachment_store_full')]) {
    assert.equal(c.imageResendable(r, on), true, r.code);
  }
  assert.equal(c.imageFailText(res(0, 'timeout'), on, t), t.imageUnknown);
  assert.equal(c.imageFailText(res(409, 'too_many_files'), on, t), t.errors.too_many_files);
  assert.equal(c.imageFailText(res(415, 'unsupported_file_type'), on, t), t.errors.unsupported_file_type);
});

test('landedImages は、届いていた画像を大きさで見分け、1 件につき 1 枚だけあてる', () => {
  const item = (size) => ({ file: file('image/png', size) });
  const [a, b, d] = [item(10), item(10), item(20)];
  const list = [
    { id: '1', size_bytes: 10 }, // 送れたと分かっている分
    { id: '2', size_bytes: 10, filename: 'renamed.png' },
    { id: '3', size_bytes: 20, deleted_at: '2026-12-04T05:40:33Z' },
  ];
  assert.deepEqual(c.landedImages([a, b, d], list, ['1']), [{ item: a, id: '2' }]);
  assert.deepEqual(c.landedImages([a, b, d], list, ['1', '2']), []);
  assert.deepEqual(c.landedImages([a, b], [{ id: 2, size_bytes: 10 }, { id: 4, size_bytes: 10 }], []).map((x) => x.id), ['2', '4']);
  assert.deepEqual(c.landedImages([a], null, null), []);
});

test('lastReplyAt は本人の最後の返事の日時', () => {
  const replies = [{ author_ref: 'u-1', replied_at: 'A' }, { author_ref: 'u-2', replied_at: 'B' }, { author_ref: 'u-1', replied_at: 'C' }, { author_ref: 'u-3', replied_at: 'D' }, null];
  assert.equal(c.lastReplyAt({ replies: replies }, 'u-1'), 'C');
  assert.equal(c.lastReplyAt({ replies: replies }, 'u-9'), '');
  assert.equal(c.lastReplyAt({ replies: replies }, ''), '');
  assert.equal(c.lastReplyAt(null, 'u-1'), '');
});

// 公開の openList から操作する。表示に必要な要素と応答だけを用意し、通信はしない。
const sample = { number: 'sample-1', title: '見本', kind: 'request', status: 'new', approval_state: 'pending' };
const unavailable = { error: 'ledger_unavailable' };

async function openCases(responses, detail = true) {
  class Element extends EventTarget {
    constructor(tag) {
      super();
      this.tag = tag;
      this.attrs = {};
      this.textContent = '';
    }
    appendChild(child) { this.children.push(child); }
    set textContent(value) { this.children = []; this.text = value; }
    get textContent() { return this.text + this.children.map(x => x.textContent).join(''); }
    get value() {
      if (this.tag !== 'select') return this.input || '';
      // 選択が無ければ、ブラウザと同じく先頭の値になる。
      const option = this.children.find(x => x.selected) || this.children[0];
      return option ? option.value : '';
    }
    set value(value) {
      if (this.tag === 'select') this.children.forEach(x => { x.selected = x.value === value; });
      else this.input = value;
    }
    setAttribute(k, v) { this.attrs[k] = v; }
    hasAttribute(k) { return Object.hasOwn(this.attrs, k); }
    removeAttribute(k) { delete this.attrs[k]; }
    focus() {}
    descendants() { return this.children.flatMap(x => [x, ...x.descendants()]); }
    querySelectorAll(selector) {
      const tags = selector.split(', ');
      return this.descendants().filter(x => tags.includes(x.tag) ||
        selector === '[data-focus-key="' + x.attrs['data-focus-key'] + '"]' ||
        (selector.startsWith('.') && (x.className || '').split(' ').includes(selector.slice(1))));
    }
    querySelector(selector) { return this.querySelectorAll(selector)[0]; }
  }
  const body = new Element('body');
  const document = Object.assign(new EventTarget(), {
    body, createElement: tag => new Element(tag),
    createTextNode: text => Object.assign(new Element('#text'), { textContent: text }),
  });
  const routes = {
    'GET /v1/vocab': { ...TRIAGE, statuses: [{ id: 'new', open: true }, { id: 'done', terminal: true }], approval_states: [{ id: 'pending' }] },
    'GET /v1/people/me': { person: 'p-1', roles: ['operate', 'approve'] },
    'GET /v1/people/me/unread': { numbers: [sample.number] },
    'GET /v1/cases': { cases: [sample] },
    'GET /v1/cases/sample-1': sample,
    'POST /v1/cases/sample-1/reads': null,
    ...responses,
  };
  const calls = [];
  const errors = [];
  async function fetch(url, init) {
    const key = init.method + ' ' + url.split('?')[0];
    const input = init.body && JSON.parse(init.body);
    calls.push({ key, input });
    if (!Object.hasOwn(routes, key)) errors.push(new Error(key));
    const route = routes[key];
    const data = await (typeof route === 'function' ? route(input) : route);
    if (data === null) return new Response(null, { status: 204 });
    return Response.json(data, { status: data === unavailable ? 503 : 200 });
  }
  const window = new EventTarget();
  window.console = { error: (_, error) => errors.push(error) };
  const source = require('node:fs').readFileSync(require.resolve('./assets/component.js'), 'utf8');
  require('node:vm').runInNewContext(source, { window, document, fetch, setTimeout: queueMicrotask });
  async function settle() {
    await new Promise(resolve => setImmediate(resolve));
    if (errors.length) throw errors[0];
  }
  window.Issuepost.openList(detail ? { number: sample.number } : {});
  await settle();
  return {
    body, settle, find: selector => body.querySelector(selector),
    reads: () => calls.filter(x => x.key.endsWith('/reads')).length,
    patches: () => calls.filter(x => x.key.startsWith('PATCH ')).map(x => x.input),
    async click(label) {
      const b = body.querySelectorAll('button').find(x => x.textContent === label);
      assert.ok(b && !b.disabled, label);
      b.dispatchEvent(new Event('click'));
      await settle();
    },
  };
}

test('設定から外れた状態と承認を保ち、返事の再試行でも状態を送らない', async () => {
  const w = await openCases({
    'GET /v1/cases/sample-1': { ...sample, status: 'old', approval_state: 'former' },
    'PATCH /v1/cases/sample-1': unavailable,
  });
  const text = w.find('textarea');
  text.value = '確認します';
  text.dispatchEvent(new Event('input'));
  await w.click(t.answerSend);
  await w.click(t.answerSend);
  assert.deepEqual(w.patches(), [{ reply: '確認します' }, { reply: '確認します' }]);
  assert.equal(w.find('[data-focus-key="status"]').value, 'old');
  assert.equal(w.find('[data-focus-key="approval"]').value, 'former');
});

for (const late of [false, true]) {
  test('保存後に詳細を読み直せなくても一覧に状態を反映する' + (late ? '（一覧が後着）' : ''), async () => {
    let complete;
    const page = new Promise(resolve => { complete = resolve; });
    let saved = false;
    const w = await openCases({
      'GET /v1/cases': late ? page : { cases: [sample] },
      'GET /v1/cases/sample-1': () => saved ? unavailable : sample,
      'PATCH /v1/cases/sample-1': input => {
        saved = true;
        return { ...sample, status: input.status };
      },
    });
    w.find('[data-focus-key="status"]').value = 'done';
    await w.click(t.answerSend);
    assert.ok(w.body.textContent.includes(t.reloadFailed));
    complete({ cases: [sample] });
    await w.settle();
    await w.click(t.back);
    assert.ok(w.find('tbody').textContent.includes(t.openEmpty));
    assert.ok(w.find('.issuepost-fold-btn'));
  });
}

test('一覧の読み込み中は保存結果より古い詳細が届いても、最新の状態を保つ', async () => {
  let complete;
  const page = new Promise(resolve => { complete = resolve; });
  const old = { ...sample, updated_at: '2025-01-01T00:00:00Z' };
  const w = await openCases({
    'GET /v1/cases': page,
    'GET /v1/cases/sample-1': old,
    'PATCH /v1/cases/sample-1': { ...sample, status: 'done', updated_at: '2025-01-01T00:01:00Z' },
  });
  w.find('[data-focus-key="status"]').value = 'done';
  await w.click(t.answerSend);
  assert.ok(w.body.textContent.includes(t.reloadFailed));
  complete({ cases: [old] });
  await w.settle();
  await w.click(t.back);
  assert.ok(w.find('tbody').textContent.includes(t.openEmpty));
});

test('詳細を開いて分かった状態を一覧にも反映する', async () => {
  const w = await openCases({ 'GET /v1/cases/sample-1': { ...sample, status: 'done' } }, false);
  await w.click(sample.title);
  await w.click(t.back);
  assert.ok(w.find('tbody').textContent.includes(t.openEmpty));
});

test('一覧の更新日時のほうが新しければ、古い詳細の状態に戻さない', async () => {
  const w = await openCases({
    'GET /v1/cases': { cases: [{ ...sample, status: 'done', updated_at: '2025-01-01T00:01:00Z' }] },
    'GET /v1/cases/sample-1': { ...sample, updated_at: '2025-01-01T00:00:00Z' },
  });
  await w.click(t.back);
  assert.ok(w.find('tbody').textContent.includes(t.openEmpty));
});

for (const retry of [sample, unavailable]) {
  test('戻って同じ番号を開き直したら、表示できた分だけ既読にする' + (retry === sample ? '（成功）' : '（失敗）'), async () => {
    let complete;
    const first = new Promise(resolve => { complete = resolve; });
    const replies = [first, retry];
    const w = await openCases({ 'GET /v1/cases/sample-1': () => replies.shift() });
    await w.click(t.back);
    await w.click(sample.title);
    complete(sample);
    await w.settle();
    assert.equal(w.reads(), retry === sample ? 1 : 0);
    await w.click(t.back);
    assert.equal(w.find('tbody').textContent.includes(t.unreadMark), retry !== sample);
  });
}

test('語彙と詳細の読み込みに失敗し、やり直して初めて表示できたら既読にする', async () => {
  let failed = true;
  const w = await openCases({
    'GET /v1/vocab': () => failed ? unavailable : TRIAGE,
    'GET /v1/cases/sample-1': () => failed ? unavailable : sample,
  });
  assert.equal(w.reads(), 0);
  failed = false;
  await w.click(t.retry);
  assert.equal(w.find('.issuepost-detail-title').textContent, sample.title);
  assert.equal(w.reads(), 1);
});

test('未分類の最後の1件に種別を付けると、絞り込んだ一覧は空になる', async () => {
  const item = { ...sample, kind: 'unsorted', approval_state: 'not_required' };
  const w = await openCases({
    'GET /v1/cases': { cases: [item] },
    'PATCH /v1/cases/sample-1': input => ({ ...item, kind: input.kind }),
  }, false);
  const filter = w.body.querySelectorAll('.issuepost-filter-select').find(x => x.children.some(o => o.value === 'unsorted'));
  filter.value = 'unsorted';
  filter.dispatchEvent(new Event('change'));
  await w.settle();
  const kind = w.find('.issuepost-kind-select');
  kind.value = 'bug';
  kind.dispatchEvent(new Event('change'));
  await w.click(t.kindDecide);
  assert.equal(filter.value, 'unsorted');
  assert.equal(w.find('tbody').textContent, t.listEmpty);
  assert.equal(w.find('.issuepost-more').children[0].hidden, true);
});
