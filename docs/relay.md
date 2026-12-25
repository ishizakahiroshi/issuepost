# 中継の口の置き方

台帳の部品（設計文書 §5）はブラウザの中で動くが、**台帳の合言葉はブラウザへ渡せない。**
だから各アプリは、自分の名前（同じドメイン）の下に小さな「中継の口」を 1 つ置く（§4）。
部品はそこへ話し、中継の口がサーバーの側で合言葉と「見ている人」を付けて台帳へ送る。

```
ブラウザ（部品） ──> https://app-one.example.com/kaizen/v1/...   ← アプリの中継の口
                       │ 先頭の /kaizen を外す
                       │ 合言葉と身元のヘッダーを付ける
                       ▼
                    https://ledger.example.com/v1/...              ← 台帳
```

## 中継の口がすること

1. **先頭の `<base>`（例 `/kaizen`）を外して**、同じパスで台帳へ送る
2. **決まった口だけを通す**（下の一覧）。それ以外は台帳へ送らずに 404
   - 案件番号は英数字と `_` `-` `.` だけを通す。番号の頭は台帳の設定の `source` なので、`source` に空白などを入れると、
     その案件の詳細・返事・添付は開けない（台帳は起動時のログに 1 行出す）
3. 次のヘッダーを付ける。値はすべて**アプリのサーバーの側**から取る

| ヘッダー | 中身 |
|---|---|
| `Authorization: Bearer <合言葉>` | アプリの合言葉。**ブラウザには一度も出さない** |
| `X-Issuepost-Person` | 見ている人の識別子（アプリのログインの状態から） |
| `X-Issuepost-Tenant` | その人の顧客の識別子（顧客で分かれていないアプリは付けない） |
| `X-Issuepost-Read-Tenants` | 自分の顧客のほかに読んでよい顧客（カンマ区切り・任意）。一覧・詳細・添付を開く・既読・未読でだけ広がり、書くときは `X-Issuepost-Tenant` のまま。どれも合言葉の範囲の中でなければ 403 |
| `X-Issuepost-Roles` | カンマ区切り。`approve`（承認できる）・`assign`（担当を変えられる）・`operate`（状態・返事を書け、添付を見られる。顧客は既定で自分の顧客だけ）の部分集合。無ければ空 |
| `X-Issuepost-Approvers` | そのアプリで承認できる人の識別子（カンマ区切り・50 人まで・任意）。案件が承認待ちになったとき、この人たちへ「承認をお願いします」を送る。**役割は与えない**（宛先だけ）。付けるのは報告と書き換え（`POST /v1/cases`・`PATCH`）でよい。付けなければ送らない。形の違う値と 51 人目からは台帳が外す（要求は断らない）。操作する人（`X-Issuepost-Tenant`）と同じ顧客の人だけを渡す（受け取らない設定をその顧客で引くため）。Go では `Identity.Approvers` |

4. **ブラウザから来た `X-Issuepost-*`・`Authorization`・`Cookie` は台帳へ送らない。**
   送るヘッダーは `Content-Type`・`Accept`・`If-None-Match` だけにする（並べたもの以外は送らない）
5. **転送（リダイレクト）を追わない。**時間の上限と、本文の大きさの上限を持つ
6. ログインしていない人の要求は 401 で返す（部品のファイル 2 つだけは、ログインが無くても通してよい）
7. **よそのサイトからの書き込みを通さない。**中継の口はアプリのログイン（Cookie）で人を決めるので、
   確かめないと、よそのページがログイン中の人として書き込める。GET・HEAD 以外は、次の 3 つが
   そろったときだけ通す。**身元を引く前・台帳へ送る前に**確かめる
   - `Sec-Fetch-Site` が `same-origin`。このヘッダーを送らないブラウザでは、`Origin` がアプリ自身の起点と一致。
     どちらも無ければ 403
   - `X-Requested-With: issuepost` がある（部品がすべての要求に付ける。無ければ 403）。
     これは `X-Issuepost-*` ではないので捨てる対象ではないが、台帳へは送らない
   - `Content-Type` が `application/json`（本文が空でもこの種類で来る）。`multipart/form-data` は
     `POST /v1/cases/{番号}/attachments` だけ。それ以外は 415
8. **人ごとの応答に `Cache-Control: no-store` と `Vary: Cookie` を付ける**（部品のファイル 2 つ以外のすべて）。
   台帳が何も付けなくても、アプリの前に CDN や共有キャッシュがあると、ある人の一覧や設定が別の人へ返りうる
9. **ログインの状態を読んだら、台帳へ送る前にセッションを手放す。**PHP の標準のセッションのように、開いている
   あいだ同じ人のほかの要求を待たせる仕組みでは、握ったままだと、台帳の応答を待つあいだアプリの画面も止まる

### 人の識別子は、同じ顧客のアプリのあいだで同じにする

知らせの受け取りの設定（受け取るか・受け取り先）は、**アプリごとではなく、顧客と人の組で 1 つ**
（設計文書 §8）。どのアプリの窓から設定しても、同じ人の同じ設定が変わる。
そのため、**同じ顧客を範囲に持つアプリは、同じ人に同じ識別子を付ける**（例: どのアプリも、組織の名簿にある同じ利用者 ID）。
アプリ A の `u-1001` とアプリ B の `u-1001` が別の人だと、片方の人がもう片方の人の受け取り先を
書き換えられる。識別子をそろえられないアプリには、別の顧客の識別子を割り当てる。

### 本文は読み替えない

中継の口は**本文に手を付けない。**本文に人を表す欄（`reporter_ref`・`tenant_ref`・`actor_ref`・
`author_ref` など）が書いてあっても、そのまま送ってよい。**`X-Issuepost-Person` が付いた要求では、
台帳がそれらの欄を捨てて、ヘッダーの人に置き換える。**ブラウザから来た人の識別子は信じないので、
中継の口の側で本文を直す必要は無い（直す処理を各アプリに書かせると、1 本だけ書き忘れる）。

ヘッダーがあるときは、台帳が役割でも止める。状態・約束した期日・返事・関連・種別・区分は `operate`、
承認・保留の期限は `approve`、担当は `assign`。持っていなければ 403。
承認の要る種別を要らない種別へ変えるのは、承認を外すことになるので `approve` も要る。
**`involved_only` のアプリで承認のお願いを送るなら、承認する人には `operate` も付ける。**`approve` だけの人は、
関わっていない案件を開けず、お願いを受けても承認できない。
添付は、報告した本人か `operate` を持つ人だけが足せる。本人が足せるのは 1 件につき
`attachments.max_files` 枚までで、中身が png・jpeg・webp のものだけ（名乗った種類ではなく中身で見る）。
添付を見られる（詳細に添付の欄が付き、実体を開ける）のも、報告した本人か `operate` を持つ人だけ。
一覧と詳細は、見ている人の顧客に絞る。`operate` を持つ人も、既定では絞る。
運営側が 1 つの会社にいて、どの顧客の案件にも答える構成なら、台帳の設定でその合言葉の
`[[scopes]]` に `operate_all_tenants = true` を書く。そうすると `operate` を持つ人だけは絞らない
（合言葉の範囲のすべての顧客の案件と添付を読む）。**書くのは、`operate` を運営側の人だけに付け、
人の識別子が範囲のすべての顧客で一意なとき（例: グループで共通の社員の番号）だけにする。**
顧客ごとに同じ識別子が別の人を指すと、既読と「自分」の見分けが混ざる。
人ごとに読める顧客が違うアプリ（管理者は自分の会社と、許された会社を読み、書くのは自分の会社だけ）は、
中継の口が `X-Issuepost-Read-Tenants`（Go の `Identity.ReadTenants`）で読める顧客を渡す。これも、人の識別子が
渡す顧客のすべてで一意なときだけ使う。
合言葉の `[[scopes]]` に `involved_only = true` を書くと、`operate` を持たない人には、関わった案件
（報告した本人か「同じです」を押した案件）の詳細だけを返し、ほかの案件は「無い」と答える（書き換えも同じ）。
一覧には `locked` の印を付け（部品は押せない行にする）、報告した人・担当・発生した URL・元の ID・期日を出さない。
報告した人の識別子は本人の案件にだけ残す。検知した異常は一覧にも出さない。既定では書かない（同じ顧客の人は
どの案件の詳細も読める）。**これは同じ顧客の中で、関わっていない案件がたまたま目に入らないようにする仕組みで、
顧客の中の秘密を守る境界ではない。**同じ顧客の人は「同じです」を押せば、その案件の詳細を読める。
報告の本文の `legacy_ref`（アプリ側の元の ID）と `promised_due`（約束した期日）は、
アプリのサーバーだけが付けるものなので、ヘッダーがある要求では 400 で断る。
**ヘッダーの無い呼び出し（サーバー同士の既存の使い方）は、今までどおり動く。**

### 通す口

| メソッド | パス（`<base>` を外したあと） |
|---|---|
| GET・HEAD | `/v1/component.js`・`/v1/component.css`（ログイン不要） |
| GET | `/v1/vocab` |
| GET・POST | `/v1/cases` |
| GET・PATCH | `/v1/cases/{番号}` |
| POST | `/v1/cases/{番号}/people`・`/replies`・`/attachments`・`/reads` |
| GET | `/v1/cases/{番号}/attachments/{id}`（id は数字だけ。添付の実体） |
| GET | `/v1/people/me`・`/v1/people/me/unread` |
| GET・PUT | `/v1/people/me/notify` |
| POST | `/v1/people/me/notify/test` |

関連（`links`）・添付の削除・人の名指し（`/v1/people/{ref}`）は部品が使わないので通さない。

### 名前の口（任意。中継の口が自分で答える）

台帳は名簿を持たないので、案件の人の欄（報告した人・担当・返事を書いた人）は識別子のまま返る。
部品は `GET /v1/names?refs=<識別子をカンマで>`（`<base>` を外したあと）で、**アプリに**名前を聞く。
この口は**台帳へ送らず、中継の口が自分の名簿から答える。**

- 応答は `{"ok":true,"names":{"<識別子>":"<名前>"}}`。引けない・見せない識別子は入れない（部品はその識別子をそのまま出す）
- 返すのは、**見ている人に見せてよい人の名前だけ**（例: 同じ顧客の人）。頼まれていない識別子を返さない
- 1 回に 200 件まで。ログインしていなければ 401。人ごとの応答なので `Cache-Control: no-store` と `Vary: Cookie`
- 置かないアプリは 404 を返せばよい。部品は 404 を見て、その窓の中ではもう聞かない

Go の `relay` では、`Config.Names` に名簿を引く関数を渡すと、この口を中継の口が答える（渡さなければ 404）。

## Go で置く

`github.com/ishizakahiroshi/issuepost/relay` を使う。`Identify` にアプリのログインの状態から
人を返す関数を渡す。**ブラウザが送ってきた値（ヘッダー・本文・問い合わせ文字列）から作らない。**

```go
h, err := relay.New(relay.Config{
	LedgerURL: "https://ledger.example.com",
	Token:     os.Getenv("ISSUEPOST_TOKEN"), // アプリのサーバーの設定から
	Base:      "/kaizen",
	// アプリ自身の起点。Sec-Fetch-Site を送らないブラウザからの書き込みは、Origin がこれと一致したときだけ通す。
	AllowedOrigins: []string{"https://app-one.example.com"},
	Identify: func(r *http.Request) (relay.Identity, error) {
		s, ok := sessions.From(r) // アプリのログインの状態
		if !ok {
			return relay.Identity{}, errors.New("not signed in")
		}
		roles := []string{}
		if s.CanApprove {
			roles = append(roles, relay.RoleApprove)
		}
		if s.IsStaff {
			roles = append(roles, relay.RoleOperate, relay.RoleAssign)
		}
		return relay.Identity{Person: s.UserID, Tenant: s.CustomerID, Roles: roles}, nil
	},
	// 任意。人の識別子を名前へ引く（名前の口）。見ている人に見せてよい人だけを返す。
	Names: func(r *http.Request, id relay.Identity, refs []string) (map[string]string, error) {
		return directory.NamesInCustomer(r.Context(), id.Tenant, refs) // アプリの名簿
	},
	// MaxBodyBytes: 0 なら 11 MiB（画像 1 枚 10MB と余白）。Timeout: 0 なら 30 秒。
})
if err != nil {
	log.Fatal(err) // 設定が足りなければ、穴の空いた口を作らずに止まる
}
mux.Handle("/kaizen/", h)
```

画面には次の 2 行を入れる。

```html
<link rel="stylesheet" href="/kaizen/v1/component.css">
<script src="/kaizen/v1/component.js" data-issuepost-base="/kaizen" defer></script>
```

`data-issuepost-base` は、**部品を読み込む `script` 要素そのものに**付ける（ページのほかの要素からは読まない）。
受けるのは `/` 1 つで始まる同じサイトのパスだけで、`//host`・`https://...`・`../` は受けない。

部品の窓に書きかけがあるあいだは、ページを離れる前にブラウザの確かめが出る。時間切れのログアウトのような、
アプリが自分でする画面の移動でも出る。窓を閉じたあとと、書いたものが無いときは出ない。

### 知らせの「開く」から案件を開く

知らせに載る開く先は、台帳の設定（`[[notify.case_urls]]` と、部屋あての `open_template`）に、アプリごとに書く。
書くのは**部品を読み込んでいるアプリの画面**で、中継の口の場所（`/kaizen`）ではない。例:

```toml
[[notify.case_urls]]
source = "app_one"
template = "https://app-one.example.com/home#{number}"
```

部品は URL の `#` を自分では読まない（`#` はアプリの物なので）。受けた画面で番号を取り出し、`openList` に渡す。

```html
<script>
(function () {
  function openFromHash() {
    var m = /^#(app_one-[0-9]+)$/.exec(location.hash); // このアプリの番号の形だけを受ける
    if (!m || !window.Issuepost) return;
    // 消しておく。残すと、読み直すたびに開き、同じ知らせをもう一度押しても何も起きない
    history.replaceState(history.state, '', location.pathname + location.search);
    window.Issuepost.openList({ number: m[1] });
  }
  document.addEventListener('DOMContentLoaded', openFromHash); // 部品は defer なので、このときには読み込まれている
  window.addEventListener('hashchange', openFromHash);
})();
</script>
```

ログインの画面を通るアプリでは、ログインのあとも `#` の番号が残るようにする（多くは落ちる）。番号が形に合わないか
渡らなければ、一覧だけが開く。その人が見られない案件は「見つかりませんでした」になる。

## PHP で置く（見本）

`/kaizen/` の下の要求をこのファイルへ回す（前段の書き換え規則で）。値はすべて合成。
添付（multipart）をそのまま台帳へ送るため、このファイルでは `enable_post_data_reading = Off` にする
（`.user.ini` などで。On のままだと PHP が multipart を先に読んでしまい、`php://input` が空になる）。

```php
<?php
// 中継の口の見本。合言葉は環境から取り、ブラウザへは出さない。
// 読んだらすぐ閉じる。開いたままだと、台帳の応答を待つあいだ、同じ人のアプリの画面も待たされる。
session_start(); $user = $_SESSION['user'] ?? null; session_write_close();  // アプリのログインの状態
const LEDGER = 'https://ledger.example.com';
const BASE = '/kaizen';
const APP_ORIGIN = 'https://app-one.example.com';         // アプリ自身の起点
const MAX_BODY = 11 * 1024 * 1024;
$n = '(?!\.\.?(?:/|$))[A-Za-z0-9_.-]{1,110}';                  // 案件番号。`.` と `..` は通さない
$routes = [
  'GET'   => "#^/v1/(component\\.(js|css)|vocab|cases|cases/$n|cases/$n/attachments/[0-9]{1,20}|people/me(/unread|/notify)?)$#",
  'HEAD'  => '#^/v1/component\.(js|css)$#',
  'POST'  => "#^/v1/(cases|cases/$n/(people|replies|attachments|reads)|people/me/notify/test)$#",
  'PATCH' => "#^/v1/cases/$n$#",
  'PUT'   => '#^/v1/people/me/notify$#',
];
function fail(int $status, string $code) {
  http_response_code($status); header('Content-Type: application/json');
  exit(json_encode(['ok' => false, 'error' => $code]));
}
$method = $_SERVER['REQUEST_METHOD'];
$path = parse_url($_SERVER['REQUEST_URI'], PHP_URL_PATH);
$rest = substr($path, strlen(BASE));
if (strpos($path, BASE . '/') !== 0 || strpos($path, '%') !== false
    || !isset($routes[$method]) || !preg_match($routes[$method], $rest)) fail(404, 'not_found');
if ($method !== 'GET' && $method !== 'HEAD') {            // よそのサイトからの書き込みを通さない
  $site = $_SERVER['HTTP_SEC_FETCH_SITE'] ?? '';
  if ($site !== '' ? $site !== 'same-origin' : ($_SERVER['HTTP_ORIGIN'] ?? '') !== APP_ORIGIN) fail(403, 'cross_site_request');
  if (($_SERVER['HTTP_X_REQUESTED_WITH'] ?? '') !== 'issuepost') fail(403, 'cross_site_request');
  $type = strtolower(trim(explode(';', $_SERVER['CONTENT_TYPE'] ?? '')[0]));
  $attach = $method === 'POST' && preg_match("#^/v1/cases/$n/attachments$#", $rest) === 1;
  if ($type !== 'application/json' && !($type === 'multipart/form-data' && $attach)) fail(415, 'unsupported_media_type');
}
$public = preg_match('#^/v1/component\.(js|css)$#', $rest) === 1;
if (!$public && (!$user || trim((string)($user['id'] ?? '')) === '')) fail(401, 'not_signed_in');  // 空の識別子も
$body = file_get_contents('php://input', false, null, 0, MAX_BODY + 1);
if (strlen($body) > MAX_BODY) fail(413, 'request_too_large');
$headers = ['Authorization: Bearer ' . getenv('ISSUEPOST_TOKEN')];
foreach (['CONTENT_TYPE' => 'Content-Type', 'HTTP_ACCEPT' => 'Accept', 'HTTP_IF_NONE_MATCH' => 'If-None-Match'] as $k => $h) {
  if (!empty($_SERVER[$k])) $headers[] = "$h: " . $_SERVER[$k];   // 並べたものだけ渡す
}
if (!$public) {                                           // 識別子に改行が入らないことはアプリが保証する
  $headers[] = 'X-Issuepost-Person: ' . $user['id'];
  if (!empty($user['tenant'])) $headers[] = 'X-Issuepost-Tenant: ' . $user['tenant'];
  $headers[] = 'X-Issuepost-Roles: ' . implode(',', $user['roles']);  // approve / assign / operate
  $reads = array_filter($user['read_tenants'] ?? [], fn($t) => is_string($t) && $t !== '' && strpbrk($t, ",\r\n") === false);
  if (count($reads) !== count($user['read_tenants'] ?? [])) fail(500, 'identity_invalid');  // カンマ・改行を含む値は送らない
  if ($reads) $headers[] = 'X-Issuepost-Read-Tenants: ' . implode(',', $reads);  // 任意
  $approvers = array_filter($user['app_approvers'] ?? [], fn($p) => is_string($p) && $p !== '' && strpbrk($p, ",\r\n") === false);
  if ($approvers) $headers[] = 'X-Issuepost-Approvers: ' . implode(',', $approvers);  // 任意。承認のお願いの宛先（50 人まで）
}
$query = $_SERVER['QUERY_STRING'] ?? '';
$ch = curl_init(LEDGER . $rest . ($query === '' ? '' : "?$query"));
$back = [];                                               // 台帳から返す見出し（並べたものだけ）
curl_setopt_array($ch, [CURLOPT_CUSTOMREQUEST => $method, CURLOPT_HTTPHEADER => $headers,
  CURLOPT_RETURNTRANSFER => true, CURLOPT_FOLLOWLOCATION => false, CURLOPT_TIMEOUT => 30,
  CURLOPT_NOBODY => $method === 'HEAD',
  CURLOPT_HEADERFUNCTION => function ($c, $line) use (&$back) {
    foreach (['ETag', 'Content-Disposition', 'Content-Security-Policy', 'Cross-Origin-Resource-Policy'] as $h) {  // 添付を開く口の 3 つも返す
      if (stripos($line, "$h:") === 0) $back[$h] = trim(substr($line, strlen($h) + 1));
    }
    return strlen($line);
  }]);
if ($body !== '') curl_setopt($ch, CURLOPT_POSTFIELDS, $body);
$out = curl_exec($ch);
$status = curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
if ($out === false) fail(502, 'ledger_unreachable');
if ($status >= 300 && $status < 400 && $status !== 304) fail(502, 'ledger_unreachable');  // 転送は追わない
http_response_code($status);
if ($type = curl_getinfo($ch, CURLINFO_CONTENT_TYPE)) header("Content-Type: $type");
foreach ($back as $h => $v) if ($v !== '' && strpbrk($v, "\r\n") === false) header("$h: $v");
if (!$public) { header('Cache-Control: no-store'); header('Vary: Cookie'); }  // 人ごとの応答を共有キャッシュに残させない
header('X-Content-Type-Options: nosniff');
echo $out;
```

ブラウザの `Cookie`・`Authorization`・`X-Issuepost-*`・`X-Requested-With` は `$headers` に入れていないので、
台帳へは届かない。本文はそのまま送る（人の欄は台帳が置き換える）。
