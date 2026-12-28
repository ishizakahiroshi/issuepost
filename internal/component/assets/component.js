/*
 * issuepost の部品 — 報告の窓・一覧と詳細・知らせの受け取りの設定・未読の数（設計文書 §5）。
 *
 * 載せ方（アプリの画面に 2 行）:
 *   <link rel="stylesheet" href="/kaizen/v1/component.css">
 *   <script src="/kaizen/v1/component.js" data-issuepost-base="/kaizen" defer></script>
 *
 * 呼び方（window.Issuepost）:
 *   open({ screenId, featureIds: [{ id, label }], environment, version, url, title, body, category, askKind })
 *     報告の窓。title・body・category（区分）は初期値で、同じ画面の書きかけがあるときは書きかけを優先する。
 *     種別を受け取った側が付けるアプリ（語彙に intake_kind がある）では、種別と区分を聞かず、
 *     category をそのまま送る（無ければ一覧の先頭）。askKind: false は、語彙が届くまで種別の欄を出さない指定
 *   openList({ number }) 一覧と詳細。number に案件の番号を渡すと、その詳細から開く（知らせの「開く」の受け口。
 *     docs/relay.md「知らせの『開く』から案件を開く」）。番号の形でないものと、渡さないときは一覧だけ
 *   mountBadge(el) 未読の数
 *   openSettings({ endpoint, note }) 知らせの受け取りの設定。endpoint: false で「自分の受け取り先」を出さず、
 *     note で中継の説明の文を差し替える
 *
 * 部品は、アプリと同じドメインに置いた中継の口（<base>/v1/...）へだけ話す。
 * **合言葉も、人を表す欄（reporter_ref・tenant_ref・actor_ref・author_ref）も、X-Issuepost-* の見出しも、
 * ブラウザからは送らない。**中継の口がログインの状態から付け、台帳はそちらを使う（設計文書 §4・取り決め 1）。
 * 本文を組む関数（buildCasePayload・buildPatchBody・buildPeopleBody）がその決まりを持つ。
 *
 * 素の JavaScript（ES2017）。外部の依存なし・ビルドなし。**利用者の文は textContent でだけ入れる。**
 * 純粋な関数は node からも読めるように module.exports へ出す（component.test.js）。
 */
(function () {
  'use strict';

  // ---------------------------------------------------------------------------
  // 画面に出す固定の文言。ここ以外に日本語の文を書かない。
  // ---------------------------------------------------------------------------
  const I18N = {
    ja: {
      close: '閉じる',
      cancel: 'やめる',
      send: '送る',
      sending: '送っています…',
      loading: '読み込んでいます…',
      retry: 'もう一度読む',
      required: '必須',
      none: '—',

      reportTitle: '気づいたことを送る',
      kindLabel: '種別',
      kindLoadFailed: '種別の一覧を読めませんでした。',
      kindMissing: '種別を選んでください。',
      categoryMissing: '区分を選んでください。',
      choose: '選んでください',
      // 種別を受け取った側が付けるアプリの窓。何を書いてよい場所かと、選ばなくてよいことを先に言う
      intakeNote: '不具合・要望・質問など、気づいたことを何でも書いてください。種類の分け方は、受け取った側で決めます。',
      intakeBodyHint: '起きたこと・してほしいこと・聞きたいことなど',
      vocabLoadFailed: '台帳の設定を読めませんでした。',
      titleLabel: 'ひとことで',
      titleMissing: '「ひとことで」を書いてください。',
      bodyLabel: 'くわしく',
      bodyHint: '起きたこと・期待したこと・手順など',
      featureLabel: '機能',
      featureNone: '選ばない',
      imagesLabel: '画像',
      imagesCount: '{n} / {max} 枚',
      imagesRule: 'png・jpeg・webp、1 枚 {mb}MB まで、{max} 枚まで。',
      dropZone: '画像をここへドラッグ、または押して選ぶ',
      pasteHint: '窓のどこを選んでいても、貼り付け（Ctrl+V）で画像が付きます。',
      capture: 'この画面を撮る',
      capturing: '撮っています…',
      captureUnsupported: 'このブラウザでは、ここから画面を撮れません。スクリーンショットを撮ってから、この窓で貼り付け（Ctrl+V）てください。',
      captureCancelled: '画面を撮るのをやめました。',
      captureFailed: '画面を撮れませんでした。スクリーンショットを撮ってから、この窓で貼り付け（Ctrl+V）てください。',
      thumbAlt: '付けた画像 {i}',
      removeImage: '付けた画像 {i} を外す',
      imagesAdded: '画像を {n} 枚付けました。',
      rejectType: '{n} 件は png・jpeg・webp ではないため付けませんでした。',
      rejectEmpty: '{n} 件は中身が空のため付けませんでした。',
      rejectSize: '{n} 件は {mb}MB を超えるため付けませんでした。',
      rejectCount: '{n} 件は {max} 枚を超えるため付けませんでした。',

      sameTitle: 'この画面で受け付けている、まだ終わっていないこと',
      sameHint: '同じことなら「同じです」を押してください。新しく書かなくても数に入ります。',
      sameButton: '同じです',
      sameDone: '「同じです」を記録しました。',
      sameAlready: 'すでに記録されています。',
      sameMine: '自分の報告',
      sameLoadFailed: '同じ画面の案件を読めませんでした（報告はこのまま送れます）。',
      sameFailed: '「同じです」を記録できませんでした。',

      draftRestored: '前に書きかけた内容を戻しました。「やめる」を押すと消えます。',
      draftMore: '前に書いた分がほかにもあります。いまの分を送るか「やめる」で閉じると、次に開いたときに戻します。',
      // 書きかけは、書いた人にだけ戻す。確かめ終わるまでは欄を止めておく
      draftChecking: '前に書きかけた内容を確かめています…',
      draftCheckFailed: '前に書きかけた内容があります。だれが見ているかを確かめられなかったので、まだ戻していません。',
      draftCheckKept: 'この窓を閉じても、「やめる」を押しても残ります。',
      draftDoubtful: '前に書きかけた内容があります。だれが書いたか確かめられませんでした。',
      draftMine: '自分が書いたので戻す',
      draftDrop: '捨てる',
      draftNew: '残したまま新しく書く',
      sendFailed: '送れませんでした。',
      sendUnknown: '台帳から番号を受け取れませんでした。受け付けられたかどうか分からないため、受け付けたとは扱いません。一覧で確かめてから、必要ならもう一度送ってください。',
      textKept: '書いた内容はこの窓に残っています。',
      sendingImages: '画像を送っています（{i} / {n}）…',
      received: '受け付けました。番号は {number} です。',
      receivedImagesFailed: '番号 {number} は受け付けました。画像 {failed} 枚は送れませんでした。',
      // 案件は受け付けられたが、画像だけ届かなかったとき
      imagesFailedAlt: '送れなかった画像 {i}',
      imagesResend: '画像だけもう一度送る',
      imagesResendHint: 'この窓を閉じると、画像は送り直せません。',
      imagesChecking: '届いている画像が無いか、確かめています…',
      imagesCheckFailed: '画像が届いているかを確かめられなかったので、まだ送り直していません。',
      imageStoreFailed: '画像の置き場へ保存できませんでした。しばらくしてから、もう一度送ってください。',
      imageUnknown: '届いたかどうか分かりません。送り直すときに確かめます。',
      openList: '一覧で見る',
      // 報告の窓の見出しの右（× の左）。書く前にも、これまでの案件をすぐ開けるように
      headList: '📋 これまでの一覧',

      listTitle: '受け付けた案件',
      filterLabel: '絞り込み',
      filterAll: 'すべて',
      filterMine: '自分の報告',
      listEmpty: '案件はありません。',
      listMineEmpty: '読み込んだ中に、自分の報告はありません。',
      openEmpty: 'まだ終わっていない案件はありません。',
      // 続き（もっと見る）が残っているとき。読み込んだ分に無いだけなので、無いと言い切らない
      listEmptyMore: '読み込んだ中に、案件はありません。「もっと見る」で続きを読めます。',
      listMineEmptyMore: '読み込んだ中に、自分の報告はありません。「もっと見る」で続きを読めます。',
      openEmptyMore: '読み込んだ中に、まだ終わっていない案件はありません。「もっと見る」で続きを読めます。',
      // 終わった案件をたたんだ 1 行。{labels} は語彙の終わりの状態の名前を「・」でつないだもの
      closedFold: '{labels}（{n} 件）',
      closedFallback: '終わったもの',
      // たたんだ中と、表に出ていない案件の未読。入口の数と画面の印が合わない理由を見せる
      closedUnread: '未読 {n} 件',
      unreadOutside: 'この一覧に出ていない未読:',
      unreadOutsideOpen: '{number} を開く（未読）',
      unreadOutsideMore: 'ほか {n} 件',
      colTitle: '件名',
      colReporter: '報告した人',
      colCreatedDate: '受け付けた日',
      today: '今日',
      daysAgo: '{n} 日前',
      assigneeFilterLabel: '担当',
      assigneeFilterAll: 'みんな',
      assigneeFilterMe: '自分',
      assigneeFilterNone: 'まだ誰も',
      assigneeNotYet: 'まだ',
      loadMore: 'もっと見る',
      listLoadFailed: '一覧を読めませんでした。',
      contextFailed: '一部を読めなかったので、操作の欄や状態の言葉を出せていません。',
      unreadMark: '未読',
      back: '一覧へ戻る',
      detailLoadFailed: '案件を読めませんでした。',
      detailStale: '案件を読み直せませんでした。出ているのは、前に読んだ内容です。',
      colNumber: '番号',
      colKind: '種別',
      colEnvironment: '環境',
      colCategory: '区分',
      categoryLabel: '区分',
      filterAny: 'すべて',
      colStatus: '状態',
      colApproval: '承認',
      colApprovalReason: '承認の理由',
      colWaiting: '誰待ち',
      colAssignee: '担当',
      colScreen: '画面',
      colCreated: '受け付けた日時',
      colPeople: '同じことの人数',
      metaSep: ' ・ ',
      noAssignee: 'なし',
      lockedNote: '詳細は、報告した人と「同じです」を押した人、運営だけが見られます',
      bodyHeading: 'くわしく',
      repliesHeading: '返事',
      repliesEmpty: '返事はまだありません。',
      attachmentsHeading: '添付',
      attachmentsEmpty: '添付はありません。',
      attachmentDeleted: '（消去済み）',
      attachmentOpen: '{name} を別のタブで開く',
      notifyFailed: 'この案件の知らせを送れなかったことがあります（{n} 件）',
      me: '自分',
      actionsHeading: '操作',
      colNotify: '通知',
      // 報告した人などへの知らせの結果（運営側だけに出す）
      notifyStates: { sent: '送信済み', failed: '送れず', not_attempted: '未送信', off: '受け取らない設定' },
      notifyNever: 'まだ送っていません',
      notifyAt: '{state}（{at}）',
      resend: 'もう一度送る',
      resent: 'もう一度送りました。結果は「通知」の欄に出ます。',
      // 承認できる人へのお願いの結果（承認待ちのあいだ、運営側だけに出す）
      askStates: { sent: 'お願いは送信済み', failed: 'お願いが届いていない人がいます', not_attempted: 'お願いを送れていません', off: '承認する人が、知らせを受け取らない設定です' },
      askAgain: 'もう一度お願いする',
      askedAgain: 'もう一度お願いしました。結果は「承認」の欄に出ます。',
      askFailed: 'お願いを送れませんでした。',
      resendFailed: 'もう一度送れませんでした。',
      statusLabel: '状態',
      approvalLabel: '承認',
      approvalNote: '理由（任意・報告した人にも見えます）',
      apply: '変える',
      // 種別と区分を付ける操作（受け取った側だけ）
      kindSelectFor: '{number} の種別',
      kindDecide: '決める',
      kindDecided: '{number} の種別を「{kind}」にしました。',
      kindDecideFailed: '{number} の種別を変えられませんでした。',
      kindLockedNote: '承認の要る種別です。種別を変えられるのは、承認できる人だけです。',
      kindAsksApproval: 'この種別にすると承認待ちになり、承認できる人へ知らせが届きます。',
      // 状態と返事は 1 つの操作で送る（報告した人に届く知らせを 1 通にするため）
      replyLabel: '返事（任意）',
      answerSend: '送る',
      answerMissing: '状態を変えるか、返事を書いてください。',
      assigneeLabel: '担当の識別子',
      assigneeSet: '担当にする',
      assigneeMe: '自分を担当にする',
      assigneeClear: '担当を外す',
      assigneeMissing: '担当の識別子を入れてください。',
      assigneeChecking: '名前を確かめています…',
      assigneeUnknown: '「{ref}」の名前を引けませんでした。打ち間違いでなければ、もう一度「担当にする」を押してください。',
      assigneeDone: '担当を {name} にしました。',
      changed: '変えました。',
      // 送ったあとの文。台帳に保存できたことと、知らせが届いたことを分ける（知らせを送らない案件もある）
      replied: '送りました。知らせを送ったときは、結果が「通知」の欄に出ます。',
      repliedSent: '送りました。知らせを受け取る人には届きました。',
      repliedOff: '送りました。相手は知らせを受け取らない設定なので、画面を開くまで気づきません。',
      repliedMissed: '送りました。ただし、知らせが届いていない人がいます。「通知」の欄の「もう一度送る」で送り直せます。',
      repliedSaved: '送りました。',
      reloadFailed: '表示を読み直せませんでした。一覧へ戻って、開き直してください。',
      actionFailed: '変えられませんでした。',
      // ほかの人が先に変えていたとき（errors.case_changed の言い方を、その場の操作に合わせたもの）
      conflictReading: 'ほかの人が先に変えました。いまの内容を読み直しています…',
      conflictReply: 'ほかの人が先に変えました。状態の選択はいまの値に戻りました。いまの内容を確かめてから、状態を選び直して送ってください。',
      conflictStale: 'ほかの人が先に変えましたが、いまの内容を読み直せませんでした。表示は前のままなので、この窓を閉じて開き直してから操作してください。',
      replyFailed: '送れませんでした。書いた返事は残っています。',
      replyUnknown: '届いたかどうか分かりません。上の状態と返事を確かめて、入っていなければもう一度送ってください。書いた返事は残っています。',
      replyChecking: '届いたかどうか分かりません。確かめています…',
      replyStatusKept: '選んだ状態も残しています。',
      replyStatusMoved: 'ほかの人が状態を変えたので、状態の選択はいまの値に戻りました。変えるときは、選び直してから送ってください。',
      replyUncheckable: '届いたかどうかを確かめられませんでした。もう一度送ると、同じ返事が 2 つになるかもしれません。少し待ってから一覧に戻って開き直し、入っていないことを確かめてから送ってください。書いた返事は残っています。',
      replyRestored: '前に書きかけた返事を戻しました。',
      // 「誰待ち」の見せ方。台帳の語彙が waiting_label を返せばそちらを使う。
      waiting: { us: '運営側', them: '業務側', none: '—' },

      settingsTitle: '知らせの受け取り',
      settingsLoadFailed: '受け取りの設定を読めませんでした。',
      notifyEnabled: '案件が動いたら、知らせを受け取る',
      relayNote: '中継で届く人は、受け取り先を登録しなくても知らせが届きます。',
      relayLast: '中継での最後の結果: {result}（{at}）',
      // 自分の受け取り先の欄を出さないアプリ向け。届け方が 1 つなので「中継」と言わない
      lastNotice: '最後の知らせ: {result}（{at}）',
      endpointHeading: '自分の受け取り先',
      endpointNone: '登録していません。',
      endpointRegistered: '登録済み: 末尾 …{tail}',
      endpointLast: '最後の結果: {result}（{at}）',
      endpointInput: '受け取り先の URL（チャットの受信 Webhook）',
      endpointSave: '登録する',
      endpointSaved: '登録しました。URL は末尾だけを表示します。',
      endpointMissing: 'URL を貼ってください。',
      endpointNotHttps: 'https:// で始まる URL を貼ってください。',
      endpointTest: '試しに 1 通送る',
      endpointTesting: '送っています…',
      endpointRemove: '外す',
      endpointRemoveConfirm: '外すと、この受け取り先へは知らせを送りません。外しますか。',
      endpointRemoved: '外しました。',
      saved: '保存しました。',
      saveFailed: '保存できませんでした。',
      testFailed: '試しに送れませんでした。',
      testResults: {
        ok: '送りました。届いたかを確かめてください。',
        http_error: '受け取り先がエラーを返しました。',
        bad_response: '受け取り先の応答が想定と違いました。',
        timeout: '受け取り先が時間内に応えませんでした。',
        network: '受け取り先へつながりませんでした。',
        not_allowed: 'この受け取り先は使えません（許可されていない宛先）。',
        no_endpoint: '受け取り先が登録されていません。',
        unknown: '結果が分かりませんでした（{result}）。',
      },
      deliveryStatus: {
        ok: '届いた',
        http_error: '相手がエラーを返した',
        bad_response: '相手の応答が想定と違った',
        timeout: '時間切れ',
        network: 'つながらなかった',
        not_allowed: '許可されていない宛先',
        no_route: '届け先が無い',
        no_endpoint: '登録が無い',
        skipped_disabled: '受け取らない設定',
      },

      badgeSr: '未読 {n} 件',

      errors: {
        network: '台帳へつながりませんでした。通信を確かめてください。',
        timeout: '時間内に応答がありませんでした。',
        redirected: 'ログインの状態が切れたかもしれません。この画面は閉じずに、別のタブでログインし直してから、もう一度試してください。',
        bad_response: '台帳の応答を読めませんでした。',
        invalid_request: '送った内容を台帳が受け付けませんでした。',
        invalid_key: 'アプリと台帳の間の認証に失敗しました。アプリの担当者に知らせてください。',
        out_of_scope: 'この案件は、このアプリからは扱えません。',
        not_found: '案件が見つかりませんでした。',
        ledger_unavailable: '台帳が止まっているか、保存できませんでした。しばらくしてから、もう一度試してください。',
        title_too_long: '「ひとことで」が長すぎます（255 文字まで）。',
        body_too_long: '文が長すぎます。',
        // 書きかけは × で閉じても残る。画面ごと開き直すと消えるので、そうは勧めない
        unknown_kind: '種別が台帳の一覧にありません。この窓を「×」で閉じて、もう一度開いてください。',
        unknown_category: '区分が台帳の一覧にありません。この窓を「×」で閉じて、もう一度開いてください。',
        unknown_status: '状態が台帳の一覧にありません。この窓を「×」で閉じて、もう一度開いてください。',
        unknown_approval_state: '承認の値が台帳の一覧にありません。この窓を「×」で閉じて、もう一度開いてください。',
        hold_without_hold_state: '保留の期限は、承認を保留にするときだけ付けられます。',
        case_changed: 'ほかの人が先に変えました。いまの内容を確かめてから、もう一度操作してください。',
        role_required: 'この操作をする権限がありません。',
        nothing_to_resend: '送り直せる知らせがありません。',
        file_too_large: '画像が大きすぎます。',
        unsupported_file_type: 'png・jpeg・webp の画像ではないため、付けられません。',
        too_many_files: 'この案件に付けられる枚数を超えています。',
        attachment_store_full: '画像の置き場がいっぱいです。',
        attachments_not_configured: 'この台帳は画像を受け付けない設定です。',
        attachment_not_removed: '添付を消せませんでした。しばらくしてから、もう一度消してください。',
        endpoint_not_allowed: 'この URL は受け取り先に登録できません。',
        status401: 'ログインの状態を確かめられませんでした。この画面は閉じずに、別のタブでログインし直してから、もう一度試してください。',
        status403: 'この操作をする権限がありません。',
        status404: '見つかりませんでした。',
        status413: '送ろうとしたものが大きすぎます。',
        status5xx: '台帳か中継の口でエラーが起きました。しばらくしてから、もう一度試してください。',
        generic: '台帳がエラーを返しました（{status}）。',
      },
    },
  };

  // 画像の既定の上限（設計文書 §5）。台帳の語彙が attachments を返せば、そちらで上書きする。
  const DEFAULT_LIMITS = Object.freeze({
    maxFiles: 5,
    maxFileBytes: 10 * 1024 * 1024,
    types: Object.freeze(['image/png', 'image/jpeg', 'image/webp']),
  });

  const TITLE_MAX = 255; // cases.title VARCHAR(255)。超えると台帳は切らずに拒否する
  const URL_MAX = 1024; // cases.url VARCHAR(1024)
  const REF_MAX = 128; // assignee_ref などの識別子
  const NOTE_MAX = 1024; // case_events.note
  const POLL_MS = 60000; // 未読の数を読み直す間隔
  // 保存のあと、読み直すまでの待ち。知らせは台帳の裏で送るので、すぐ読むと結果がまだ無い
  const SETTLE_MS = 1500;
  const REQUEST_TIMEOUT_MS = 20000;
  const UPLOAD_TIMEOUT_MS = 60000;
  const SAME_SCREEN_MAX = 10; // 窓の上に並べる「同じ画面の案件」の上限
  const UNREAD_OUTSIDE_MAX = 10; // 一覧の上に並べる「出ていない未読」の上限

  const hasOwn = function (obj, key) {
    return obj !== null && obj !== undefined && Object.prototype.hasOwnProperty.call(obj, key);
  };

  // ---------------------------------------------------------------------------
  // 純粋な関数（DOM に触らない。component.test.js が node で確かめる）
  // ---------------------------------------------------------------------------

  /** {name} を値で置き換える。知らない名前はそのまま残す。 */
  function fmt(template, params) {
    return String(template).replace(/\{(\w+)\}/g, function (all, key) {
      return hasOwn(params, key) ? String(params[key]) : all;
    });
  }

  /**
   * 中継の口の場所を整える。前後の空白と末尾の / を落とす。
   * **同じサイトの中の、/ 1 つで始まるパスだけを受ける。**"//host"・"/\host"・"https://..."・
   * "../" は別のサイトや上の階層を指せる。受けると、報告の文・画像・受け取り先の URL が
   * よそへ送られる。受けられないものは空（このサイトの /v1/...）にする。
   */
  function normalizeBase(base) {
    if (typeof base !== 'string') return '';
    let b = base.trim();
    while (b.length > 0 && b.charAt(b.length - 1) === '/') b = b.slice(0, -1);
    if (b !== '' && !/^(?:\/(?!\.{1,2}(?:\/|$))[^/\\\s?#%:]+)+$/.test(b)) return '';
    return b;
  }

  /** data-issuepost-base が無いとき、src の "<base>/v1/component.js" から <base> を取る。 */
  function baseFromSrc(src) {
    if (typeof src !== 'string') return '';
    const m = /^(.*?)\/v1\/component\.js(?:[?#].*)?$/.exec(src.trim());
    return m ? normalizeBase(m[1]) : '';
  }

  /** <base> と台帳のパスと問い合わせ文字列から URL を組む。空の値は付けない。 */
  function apiUrl(base, path, query) {
    const p = String(path || '');
    let url = normalizeBase(base) + (p.charAt(0) === '/' ? p : '/' + p);
    const parts = [];
    if (query) {
      Object.keys(query).forEach(function (key) {
        const v = query[key];
        if (v === undefined || v === null || v === '') return;
        parts.push(encodeURIComponent(key) + '=' + encodeURIComponent(String(v)));
      });
    }
    if (parts.length > 0) url += (url.indexOf('?') >= 0 ? '&' : '?') + parts.join('&');
    return url;
  }

  /** /v1/cases/{number}[/sub]。番号は 1 つの区切りとして符号化する。 */
  function casePath(number, sub) {
    let p = '/v1/cases/' + encodeURIComponent(String(number));
    if (sub) p += '/' + sub;
    return p;
  }

  /**
   * 添付を開く道（/v1/cases/{番号}/attachments/{id}）。id が 1〜20 桁の数字でなければ空。
   * **台帳から来た値をそのまま道に入れない。**番号は符号にし、id は数字だけを通す。
   */
  function attachmentPath(number, id) {
    const s = typeof id === 'number' ? String(id) : (typeof id === 'string' ? id : '');
    if (!/^[0-9]{1,20}$/.test(s) || typeof number !== 'string' || number === '') return '';
    return casePath(number, 'attachments') + '/' + s;
  }

  /**
   * openList に渡された案件の番号。中継の口が通す形（英数字と _ - . だけ・110 文字まで・「.」と「..」は不可）で
   * なければ空。クリックの処理にそのまま渡されたイベントのような、番号の無いものも空。
   */
  function caseNumberFrom(opts) {
    const v = opts && typeof opts === 'object' ? opts.number : null;
    return typeof v === 'string' && v !== '.' && v !== '..' && /^[A-Za-z0-9_.-]{1,110}$/.test(v) ? v : '';
  }

  /**
   * 要求の見出し。**身元の見出し（Authorization・X-Issuepost-*）は付けない。**付けるのは中継の口。
   * どの要求にも X-Requested-With: issuepost を付ける（中継の口がよそのサイトからの書き込みを断る目印。
   * よそのサイトは事前確認なしにこの見出しを付けられない・取り決め 1）。
   * kind が 'json' なら Content-Type: application/json。multipart は Content-Type を書かない
   * （境界の文字列はブラウザが付ける）。
   */
  function requestHeaders(kind) {
    const headers = { Accept: 'application/json', 'X-Requested-With': 'issuepost' };
    if (kind === 'json') headers['Content-Type'] = 'application/json';
    return headers;
  }

  const ATTACHMENTS_PATH = /^\/v1\/cases\/[^/]+\/attachments$/;

  /**
   * 要求の種類を決める。中継の口は GET・HEAD 以外を、Content-Type が application/json のときだけ通す。
   * 例外は添付の口だけで、そこは multipart/form-data。
   *   'none'      GET・HEAD（本文も Content-Type も無い）
   *   'json'      それ以外。本文が無い口（reads・notify/test）も Content-Type は付ける
   *   'multipart' POST /v1/cases/{number}/attachments に FormData を送るときだけ
   *   'invalid'   それ以外の口へ FormData を送ろうとした（送らずに止める）
   */
  function requestKind(method, path, isForm) {
    const m = String(method || 'GET').toUpperCase();
    const p = String(path || '');
    if (isForm) return m === 'POST' && ATTACHMENTS_PATH.test(p) ? 'multipart' : 'invalid';
    if (m === 'GET' || m === 'HEAD') return 'none';
    return 'json';
  }

  /** 表示のための件名の切り方。文字（コードポイント）で数え、超えたら末尾を … にする。 */
  function truncateTitle(title, max) {
    if (title === null || title === undefined) return '';
    const limit = Math.max(1, Math.floor(Number(max)) || 60);
    const chars = Array.from(String(title).replace(/\s+/g, ' ').trim());
    if (chars.length <= limit) return chars.join('');
    return chars.slice(0, limit - 1).join('') + '…';
  }

  /** 未読の数の表示。0 や読めない値は空（バッジを出さない）、100 以上は 99+。 */
  function unreadBadgeText(count) {
    if (count === null || count === undefined || count === '') return '';
    const n = Number(count);
    if (!isFinite(n) || n < 1) return '';
    const whole = Math.floor(n);
    return whole > 99 ? '99+' : String(whole);
  }

  /** 台帳の語彙に attachments の上限があればそれを、無ければ既定を使う。 */
  function limitsFrom(vocab) {
    const lim = { maxFiles: DEFAULT_LIMITS.maxFiles, maxFileBytes: DEFAULT_LIMITS.maxFileBytes, types: DEFAULT_LIMITS.types.slice() };
    const a = vocab && vocab.attachments;
    if (a && typeof a === 'object') {
      if (typeof a.max_files === 'number' && a.max_files >= 1) lim.maxFiles = Math.floor(a.max_files);
      if (typeof a.max_file_bytes === 'number' && a.max_file_bytes >= 1) lim.maxFileBytes = Math.floor(a.max_file_bytes);
    }
    return lim;
  }

  /**
   * 画像の検査。既に付いている枚数を数えたうえで、受けるものと断るもの（理由つき）に分ける。
   * 理由: type（png・jpeg・webp でない）・empty（0 バイト）・size（上限を超える）・count（枚数を超える）
   */
  function checkImages(files, existingCount, limits) {
    const lim = limits || DEFAULT_LIMITS;
    const accepted = [];
    const rejected = [];
    let count = Math.max(0, Math.floor(Number(existingCount)) || 0);
    Array.from(files || []).forEach(function (file) {
      let reason = '';
      const type = file && typeof file.type === 'string' ? file.type.toLowerCase() : '';
      if (!file || lim.types.indexOf(type) < 0) reason = 'type';
      else if (!(file.size > 0)) reason = 'empty';
      else if (file.size > lim.maxFileBytes) reason = 'size';
      else if (count >= lim.maxFiles) reason = 'count';
      if (reason) {
        rejected.push({ file: file, reason: reason });
      } else {
        accepted.push(file);
        count += 1;
      }
    });
    return { accepted: accepted, rejected: rejected };
  }

  /** 断った画像の知らせ方。理由ごとに 1 文。 */
  function imageRejectMessage(rejected, limits, t) {
    const lim = limits || DEFAULT_LIMITS;
    const n = { type: 0, empty: 0, size: 0, count: 0 };
    (rejected || []).forEach(function (r) {
      if (r && hasOwn(n, r.reason)) n[r.reason] += 1;
    });
    const mb = Math.floor(lim.maxFileBytes / (1024 * 1024));
    const lines = [];
    if (n.type) lines.push(fmt(t.rejectType, { n: n.type }));
    if (n.empty) lines.push(fmt(t.rejectEmpty, { n: n.empty }));
    if (n.size) lines.push(fmt(t.rejectSize, { n: n.size, mb: mb }));
    if (n.count) lines.push(fmt(t.rejectCount, { n: n.count, max: lim.maxFiles }));
    return lines.join(' ');
  }

  /**
   * POST /v1/cases の本文。**reporter_ref と tenant_ref は書かない**（中継の口が付ける）。
   * 台帳は本文が空の人の報告を拒否するので、「くわしく」が空なら「ひとことで」を本文にも入れる。
   * place は空の欄を送らない。URL が台帳の列より長いときは、報告ごと落ちないよう URL だけを外す。
   */
  function buildCasePayload(input, place) {
    const src = input || {};
    const title = String(src.title || '').trim();
    let body = typeof src.body === 'string' ? src.body : '';
    if (body.trim() === '') body = title;
    const payload = { origin: 'human', kind: String(src.kind || ''), title: title, body: body };
    // 区分は、設定で持つアプリだけが送る（持たないアプリの台帳は、付いた報告を断る）
    if (typeof src.category === 'string' && src.category !== '') payload.category = src.category;
    const pl = place || {};
    const out = {};
    [['screen_id', 'screenId'], ['feature_id', 'featureId'], ['environment', 'environment'], ['version', 'version'], ['url', 'url']].forEach(function (pair) {
      const v = pl[pair[1]];
      if (typeof v === 'string' && v !== '') out[pair[0]] = v;
    });
    if (out.url && Array.from(out.url).length > URL_MAX) delete out.url;
    if (Object.keys(out).length > 0) payload.place = out;
    return payload;
  }

  // PATCH /v1/cases/{number} で部品が変える欄。**変えた人（actor_ref）は入れない。**
  // 中継の口が付ける X-Issuepost-Person を台帳が使う（取り決め 1）。assignee_ref は変える値そのもの（担当）。
  const PATCH_FIELDS = ['kind', 'category', 'status', 'approval_state', 'note', 'assignee_ref', 'reply'];

  /**
   * 変える欄について、この画面に出ている値。PATCH の expected に入れて、開いたあとにほかの人が
   * 変えていたら台帳に断らせる。返事だけなら null（ほかの人が状態を変えても、返事は断らない）。
   * 種別は承認を連れて動かすので、承認も一緒に見る。
   */
  function expectedFor(c, changes) {
    const ch = changes || {};
    const out = {};
    if (hasOwn(ch, 'kind')) { out.kind = c.kind; out.approval_state = c.approval_state; }
    if (hasOwn(ch, 'category')) out.category = c.category;
    if (hasOwn(ch, 'status')) out.status = c.status;
    if (hasOwn(ch, 'approval_state')) out.approval_state = c.approval_state;
    if (hasOwn(ch, 'assignee_ref')) out.assignee_ref = c.assignee_ref;
    return Object.keys(out).length > 0 ? out : null;
  }

  /** expected の決まった 5 欄だけを写す。区分の無い案件は空文字、担当のいない案件は null にそろえる。 */
  function copyExpected(src) {
    const out = {};
    ['kind', 'status', 'approval_state'].forEach(function (key) {
      if (typeof src[key] === 'string') out[key] = src[key];
    });
    if (hasOwn(src, 'category')) out.category = typeof src.category === 'string' ? src.category : '';
    if (hasOwn(src, 'assignee_ref')) out.assignee_ref = typeof src.assignee_ref === 'string' && src.assignee_ref !== '' ? src.assignee_ref : null;
    return out;
  }

  /** PATCH の本文。決まった欄だけを写し、人を表す欄は呼ぶ側が何を渡しても入れない。 */
  function buildPatchBody(changes) {
    const src = changes || {};
    const out = {};
    PATCH_FIELDS.forEach(function (key) {
      if (!hasOwn(src, key)) return;
      const v = src[key];
      if (key === 'assignee_ref' && v === null) out[key] = null; // 担当を外す
      else if (typeof v === 'string') out[key] = v;
    });
    if (src.expected && typeof src.expected === 'object') {
      const expected = copyExpected(src.expected);
      if (Object.keys(expected).length > 0) out.expected = expected;
    }
    if (src.resend === true) out.resend = true; // 最後の知らせを送り直す（ほかの欄と一緒には送らない）
    if (src.resend_approval === true) out.resend_approval = true; // 承認のお願いを送り直す（同じ）
    return out;
  }

  /** POST /v1/cases/{number}/people の本文。足す人は中継の口が付けるので、本文は空。 */
  function buildPeopleBody() {
    return {};
  }

  /**
   * 見ている人を見分ける鍵。人と顧客の組。同じ識別子が、顧客をまたいで別の人を指すことがある。
   * 人が分からなければ空。空どうしを同じ人とみなさないこと。
   */
  function viewerKey(me) {
    const person = me && typeof me.person === 'string' ? me.person : '';
    if (person === '') return '';
    return JSON.stringify([person, typeof me.tenant === 'string' ? me.tenant : '']);
  }

  // ---- 書きかけ（下書き） ----
  // 窓を閉じても書いた文と画像を失わないよう、画面と書いた人ごとに、ページの記憶の中だけで持つ。
  // **戻すのは書いた本人にだけ。**ページを読み直さずに人が替わるアプリでも、前の人の文と画像を次の人に出さない。
  // 消すのは、案件が受け付けられたときと、本人が「やめる」か「捨てる」を押したときだけ。人が違っても消さず、本人が戻れば出す。
  // ブラウザの保存領域には書かない（画像と本文を端末に残さない・送ったことにもしない）。

  /** 書きかけを分ける鍵。画面 ID ごと。画面 ID が無い窓どうしは 1 つを分け合う。 */
  function draftKey(screenId) {
    return 'screen:' + (typeof screenId === 'string' ? screenId : '');
  }

  /**
   * 書きかけを足す。同じ人の前の分があっても置きかえずに並べる。戻した分は窓を開いたときに取り出してあるので、
   * まだ並んでいるのは、見ている人を読めないあいだに「残したまま新しく書く」で残した分だけ。
   */
  function putDraft(list, draft) {
    return (list || []).concat([draft]);
  }

  /** だれのか分からないまま足した書きかけの持ち主を決める。もう取り出した分と、人が分からないままの分には触らない。 */
  function settleDraft(list, draft, owner) {
    if (owner && (list || []).indexOf(draft) >= 0) draft.owner = owner;
  }

  /** 見ている人に戻してよい書きかけ（own）と、だれのか分からない書きかけ（doubtful）。別の人の分はどちらにも入れない。 */
  function pickDraft(list, viewer) {
    const last = function (owner) {
      const hit = (list || []).filter(function (x) { return x.owner === owner; });
      return hit.length > 0 ? hit[hit.length - 1] : null;
    };
    return { own: viewer ? last(viewer) : null, doubtful: last('') };
  }

  /** 持っておく値が無い書きかけか。種別は最初から選ばれているので数えない。 */
  function isDraftEmpty(draft) {
    if (!draft) return true;
    const text = function (v) { return typeof v === 'string' && v.trim() !== ''; };
    return !text(draft.title) && !text(draft.body) && !text(draft.feature) &&
      !(Array.isArray(draft.files) && draft.files.length > 0);
  }

  /**
   * 窓を閉じたときに書きかけをどうするか。
   * 受け付けられた（sent）か「やめる」（cancel）なら 'discard'、それ以外（×・Escape・別の窓を開いた）は 'keep'。
   * 前の書きかけを確かめ終わる前（checking）は、どう閉じても 'leave'。だれの分か分からないまま捨てず、空の欄で上書きもしない。
   */
  function draftActionOnClose(reason, sent, checking) {
    if (checking) return 'leave';
    if (sent) return 'discard';
    return reason === 'cancel' ? 'discard' : 'keep';
  }

  /** いま画像を受けないか。前の書きかけを確かめているあいだに受けると、戻す画像と入れ替わって消える。 */
  function imagesLocked(s) {
    return !!(s.busy || s.sent || s.checking);
  }

  /** 戻す値が、今の選択肢にまだあるか。無ければ空（選ばない）にする。 */
  function restorableChoice(value, allowed) {
    if (typeof value !== 'string' || value === '' || !Array.isArray(allowed)) return '';
    return allowed.indexOf(value) >= 0 ? value : '';
  }

  /** 前に選んでいた値が、いまの一覧から無くなっているか。黙って先頭の値に変えず、選び直してもらうために使う。 */
  function choiceGone(value, allowed) {
    return typeof value === 'string' && value !== '' && restorableChoice(value, allowed) === '';
  }

  /** この人の、まだ送っていない返事があるか。keys は replyDrafts の鍵（[viewerKey, 番号] の JSON）。前にいた人の分は数えない。 */
  function hasReplyDraft(keys, viewer) {
    return viewer !== '' && Array.from(keys || []).some(function (key) { return JSON.parse(key)[0] === viewer; });
  }

  /** 知らせの結果を言葉にする。台帳が運営側にだけ返す欄なので、無ければ空。withTime なら日時も付ける。 */
  function notifyStateText(c, t, withTime) {
    const n = c && c.notify && typeof c.notify === 'object' ? c.notify : null;
    if (!n || typeof n.state !== 'string') return '';
    const state = hasOwn(t.notifyStates, n.state) ? t.notifyStates[n.state] : n.state;
    const at = withTime ? formatDateTime(n.at) : '';
    return at ? fmt(t.notifyAt, { state: state, at: at }) : state;
  }

  /** 承認できる人へのお願いの結果を言葉にする。台帳が運営側にだけ、承認待ちのあいだ返す欄。無ければ空。 */
  function askStateText(c, t) {
    const n = c && c.approval_notify && typeof c.approval_notify === 'object' ? c.approval_notify : null;
    if (!n || typeof n.state !== 'string') return '';
    const state = hasOwn(t.askStates, n.state) ? t.askStates[n.state] : n.state;
    const at = formatDateTime(n.at);
    return at ? fmt(t.notifyAt, { state: state, at: at }) : state;
  }

  /** 詳細に出す承認の理由。台帳が、見せてよい人にだけ返す欄。無ければ空で、行を出さない。 */
  function approvalReasonText(c) {
    const v = c ? c.approval_reason : undefined;
    return typeof v === 'string' ? v.trim() : '';
  }

  /** 詳細に出す「知らせを送れなかった」の 1 行。notify_failed が 1 以上のときだけ。 */
  function notifyFailedText(c, t) {
    const v = c ? c.notify_failed : undefined;
    let n = 0;
    if (typeof v === 'number') n = v;
    else if (typeof v === 'string' && /^\d+$/.test(v)) n = Number(v);
    if (!isFinite(n) || n < 1) return '';
    return fmt(t.notifyFailed, { n: Math.floor(n) });
  }

  /**
   * 台帳が受け付けたかどうか分からない失敗か（通信が途中で切れた・時間切れ・読めない応答・中継の口が台帳の応答を
   * 受け取れなかった 502 と 504）。
   * **「送れませんでした」と言い切らない。**保存されたあとで返事だけが遅れたのなら、送り直すと 2 つになる。
   * 台帳が「保存できなかった」と答えたもの（503）と、断ったもの（4xx）・ログイン画面への転送は、送れていない。
   */
  function outcomeUnknown(res) {
    if (!res || res.ok) return false;
    if (['network', 'timeout', 'bad_response', 'ledger_timeout', 'ledger_unreachable'].indexOf(res.code) >= 0) return true;
    return res.status === 502 || res.status === 504;
  }

  /**
   * 届いたか分からなかった返事と状態が、台帳に入っていたか。before は送ったときに見ていた案件、after は読み直した案件。
   * 返事は、本人が書いた同じ文の数が増えたかで見る（前から同じ文があっても取り違えない）。状態と返事は台帳が
   * まとめて保存するので、返事が入っていれば状態も入っている。
   */
  function replyLanded(before, after, changes, person) {
    if (!after || !changes || !person) return false;
    if (hasOwn(changes, 'reply')) {
      const count = function (c) {
        return (c && Array.isArray(c.replies) ? c.replies : []).filter(function (r) {
          return r && r.author_ref === person && r.body === changes.reply;
        }).length;
      };
      return count(after) > count(before);
    }
    return hasOwn(changes, 'status') && after.status === changes.status;
  }

  /**
   * 送った返事と状態が台帳に入っていなかったとき、選んでいた状態をどうするか。
   * 'keep' は状態の欄へ戻す（戻さないと、送り直したときに返事だけが入る）。ほかの人が先に変えていたら 'moved' で、
   * 戻さずに伝える。状態を送っていないか、もうその状態なら空。
   */
  function unsentStatus(before, after, changes) {
    if (!before || !after || !changes || !hasOwn(changes, 'status') || after.status === changes.status) return '';
    return after.status === before.status ? 'keep' : 'moved';
  }

  /**
   * 案件を読み直せなかったとき、前に読んだ詳細を出したままにしてよいか。before と now は viewerKey。
   * 前の人が開いた詳細を次の人に見せない。見てよい人でなくなった・案件が無い、と断られたときも残さない。
   */
  function detailKeepable(before, now, res) {
    if (before !== '' && before !== now) return false;
    return [401, 403, 404].indexOf(res && res.status) < 0;
  }

  /** 台帳が画像を受け付ける設定か。受け付けない台帳は、語彙の枚数を 0 で返す（前の版の台帳には欄が無い）。 */
  function takesImages(vocab) {
    return !(vocab && vocab.attachments && vocab.attachments.max_files === 0);
  }

  /**
   * 送れなかった画像を、そのまま送り直して届く見込みがあるか。大きさ・種類・枚数で断られたものは、何度送っても同じ。
   * attachments_not_configured は、置き場の設定が無いときだけでなく、置き場へ一時的に書けなかったときにも返る。
   */
  function imageResendable(res, vocab) {
    if (!takesImages(vocab)) return false;
    const code = res && typeof res.code === 'string' ? res.code : '';
    if (['file_too_large', 'unsupported_file_type', 'too_many_files'].indexOf(code) >= 0) return false;
    return !(res && res.status === 413 && code === '');
  }

  /** 画像が送れなかった理由。 */
  function imageFailText(res, vocab, t) {
    if (res && res.code === 'attachments_not_configured' && takesImages(vocab)) return t.imageStoreFailed;
    return outcomeUnknown(res) ? t.imageUnknown : errorMessage(res, t);
  }

  /**
   * 届いたか分からなかった画像のうち、台帳に入っていたもの。大きさが同じで、送れたと分かっている添付（knownIds）でも
   * 消した添付でもないものを、1 件につき 1 枚あてる。名前は台帳が整えるので見ない。返すのは [{ item, id }]。
   */
  function landedImages(items, attachments, knownIds) {
    const used = (knownIds || []).map(String);
    const out = [];
    (items || []).forEach(function (item) {
      const hit = (attachments || []).filter(function (a) {
        return a && a.id !== undefined && a.id !== null && used.indexOf(String(a.id)) < 0 &&
          a.deleted !== true && !a.deleted_at && a.size_bytes === item.file.size;
      })[0];
      if (!hit) return;
      used.push(String(hit.id));
      out.push({ item: item, id: String(hit.id) });
    });
    return out;
  }

  /** 本人が最後に書いた返事の日時。無ければ空。 */
  function lastReplyAt(c, person) {
    const mine = (c && Array.isArray(c.replies) ? c.replies : []).filter(function (r) { return r && person && r.author_ref === person; });
    return mine.length > 0 && typeof mine[mine.length - 1].replied_at === 'string' ? mine[mine.length - 1].replied_at : '';
  }

  /**
   * 送ったあとの文と色。since（保存した日時）より前の結果は、前の知らせのものなので使わない。
   * 'sent' は「受け取る人の全員に届いた」で、受け取らない設定の人は入らない（設計文書 §8）。「報告した人に届いた」とは書かない。
   */
  function repliedMessage(c, since, t) {
    const n = c && c.notify && typeof c.notify === 'object' ? c.notify : {};
    const fresh = Date.parse(n.at) >= Date.parse(since); // 読めない日時は NaN で、偽になる
    if (fresh && n.state === 'sent') return { text: t.repliedSent, kind: 'ok' };
    if (fresh && n.state === 'off') return { text: t.repliedOff, kind: 'ok' };
    if (fresh && (n.state === 'failed' || n.state === 'not_attempted')) return { text: t.repliedMissed, kind: 'error' };
    return { text: t.replied, kind: 'ok' };
  }

  /** 貼り付けたものに文字（text/plain）があるか。 */
  function clipboardHasText(data) {
    if (!data || !data.types) return false;
    return Array.from(data.types).indexOf('text/plain') >= 0;
  }

  /** 貼り付けたものから画像のファイルを取り出す。items を先に見て、無ければ files を見る。 */
  function clipboardImages(data) {
    if (!data) return [];
    const out = [];
    Array.from(data.items || []).forEach(function (item) {
      if (item && item.kind === 'file' && /^image\//i.test(item.type || '')) {
        const f = typeof item.getAsFile === 'function' ? item.getAsFile() : null;
        if (f) out.push(f);
      }
    });
    if (out.length === 0) {
      Array.from(data.files || []).forEach(function (f) {
        if (f && /^image\//i.test(f.type || '')) out.push(f);
      });
    }
    return out;
  }

  /** 文字を打てる欄か。ここへの文字の貼り付けは邪魔しない。 */
  function isEditableTarget(el) {
    if (!el || !el.tagName) return false;
    if (el.isContentEditable) return true;
    const tag = String(el.tagName).toUpperCase();
    if (el.disabled || el.readOnly) return false;
    if (tag === 'TEXTAREA') return true;
    if (tag === 'INPUT') {
      const type = String(el.type || 'text').toLowerCase();
      return ['text', 'search', 'url', 'email', 'tel', 'password', 'number'].indexOf(type) >= 0;
    }
    return false;
  }

  /**
   * 貼り付けをどう扱うか。画像があれば付ける。ただし文字の欄に文字ごと貼ったとき
   * （表計算のセルのように、文字と絵が両方入っているもの）は、文字の貼り付けを優先して邪魔しない。
   */
  function pasteDecision(info) {
    const i = info || {};
    if (!(i.imageCount > 0)) return { attach: false, preventDefault: false };
    if (i.targetEditable && i.hasText) return { attach: false, preventDefault: false };
    return { attach: true, preventDefault: true };
  }

  /** GET /v1/people/me の roles から、出す操作を決める。 */
  function roleActions(roles) {
    const list = Array.isArray(roles) ? roles : [];
    const has = function (r) { return list.indexOf(r) >= 0; };
    return { answer: has('operate'), notify: has('operate'), approval: has('approve'), assign: has('assign') };
  }

  /** 語彙の一覧から識別子の表示名を引く。無ければ識別子をそのまま出す。 */
  function labelFor(list, id) {
    if (id === null || id === undefined) return '';
    if (Array.isArray(list)) {
      for (let i = 0; i < list.length; i++) {
        const item = list[i];
        if (item && item.id === id) return typeof item.label === 'string' && item.label !== '' ? item.label : String(id);
      }
    }
    return String(id);
  }

  /** 語彙の一覧のうち、選べる形のもの（{ id, label }）だけ。前の版の台帳には欄が無いので、無ければ空。 */
  function vocabChoices(list) {
    if (!Array.isArray(list)) return [];
    return list.filter(function (v) { return v && typeof v.id === 'string' && v.id !== ''; })
      .map(function (v) { return { id: v.id, label: labelFor([v], v.id) }; });
  }

  /** 言葉と承認の要否を引くための、台帳にある種別の全部。このアプリで選べないもの（other_kinds）も入れる。 */
  function knownKinds(vocab) {
    const a = vocab && Array.isArray(vocab.kinds) ? vocab.kinds : [];
    return vocab && Array.isArray(vocab.other_kinds) ? a.concat(vocab.other_kinds) : a;
  }

  /**
   * 選ぶ欄に並べるもの。今の値が一覧に無い（設定から外した・前に受けた）ときは、先頭に足す。
   * 足さないと、欄が別の値を選んだ姿になり、押しただけで値が変わってしまう。値の無い案件も同じ。
   */
  function choicesWith(list, id, label) {
    const out = vocabChoices(list);
    const v = typeof id === 'string' ? id : '';
    if (out.some(function (x) { return x.id === v; })) return out;
    return [{ id: v, label: typeof label === 'string' && label !== '' ? label : v }].concat(out);
  }

  /**
   * 一覧の問い合わせ。環境・区分・種別は台帳に絞らせる（読み込んだ分の中だけで絞ると、
   * まだ読んでいない案件が抜けて「無い」ように見える）。選んでいない欄は送らない。
   */
  function listQuery(filters, cursor) {
    const f = filters || {};
    const out = {};
    if (typeof f.environment === 'string' && f.environment !== '') out.environment = f.environment;
    if (typeof f.category === 'string' && f.category !== '') out.category = f.category;
    if (typeof f.kind === 'string' && f.kind !== '') out.kind = f.kind;
    if (typeof cursor === 'string' && cursor !== '') out.cursor = cursor;
    return out;
  }

  /** 同じ画面の案件の問い合わせ。環境を見分ける台帳では、同じ環境のものだけにする。 */
  function sameScreenQuery(screenId, environment, vocab) {
    const out = { screen_id: screenId, open: 1 };
    const known = vocabChoices(vocab && vocab.environments).some(function (v) { return v.id === environment; });
    if (known) out.environment = environment;
    return out;
  }

  /** 承認が要る種別か（語彙の kinds[].requires_approval）。 */
  function kindNeedsApproval(vocab, kind) {
    const kinds = knownKinds(vocab);
    for (let i = 0; i < kinds.length; i++) {
      if (kinds[i] && kinds[i].id === kind) return kinds[i].requires_approval === true;
    }
    return false;
  }

  /**
   * 種別を受け取った側が付けるアプリで、報告を受けたときに入る種別（語彙の intake_kind）。
   * 設定していないアプリでは空で、部品は今までどおり報告する人に種別を聞く。
   */
  function intakeKind(vocab) {
    const id = vocab && typeof vocab.intake_kind === 'string' ? vocab.intake_kind : '';
    return vocabChoices(vocab && vocab.kinds).some(function (v) { return v.id === id; }) ? id : '';
  }

  /**
   * この人が、この案件の種別を付け直せるか。
   * 承認の要る種別から外せるのは承認できる人だけ（台帳も同じ決まりで断る）。
   */
  function canChangeKind(vocab, can, kind) {
    return !!can && can.answer === true && intakeKind(vocab) !== '' && (can.approval === true || !kindNeedsApproval(vocab, kind));
  }

  /** 状態から「誰待ち」の表示。語彙の statuses[].waiting_label、無ければ waiting を見る。 */
  function waitingLabel(vocab, statusId, t) {
    const statuses = vocab && Array.isArray(vocab.statuses) ? vocab.statuses : [];
    for (let i = 0; i < statuses.length; i++) {
      const s = statuses[i];
      if (!s || s.id !== statusId) continue;
      if (typeof s.waiting_label === 'string' && s.waiting_label !== '') return s.waiting_label;
      if (typeof s.waiting === 'string' && s.waiting !== '') {
        return hasOwn(t.waiting, s.waiting) ? t.waiting[s.waiting] : s.waiting;
      }
    }
    return t.none;
  }

  /**
   * 失敗の知らせ方を選ぶ。部品の側で起きたこと（つながらない・時間切れ・転送された・読めない）、
   * 台帳のエラーの語、HTTP の状態の順に見る。どれにも当たらなければ状態の数字を添えて出す。
   */
  function errorMessage(err, t) {
    const e = err || {};
    const m = t.errors;
    if (typeof e.code === 'string' && e.code !== '' && hasOwn(m, e.code) && e.code.indexOf('status') !== 0 && e.code !== 'generic') {
      return m[e.code];
    }
    const s = Number(e.status) || 0;
    if (s === 400) return m.invalid_request;
    if (s === 401) return m.status401;
    if (s === 403) return m.status403;
    if (s === 404) return m.status404;
    if (s === 413) return m.status413;
    if (s >= 500 && s <= 599) return m.status5xx;
    return fmt(m.generic, { status: s || '?' });
  }

  /** 送ったあとの知らせ。画像が送れなかったときは、番号と送れなかった枚数を出す。 */
  function attachmentResultMessage(number, failed, t) {
    const f = Math.max(0, Math.floor(Number(failed)) || 0);
    return f > 0 ? fmt(t.receivedImagesFailed, { number: number, failed: f }) : fmt(t.received, { number: number });
  }

  /** 試しに送った結果の知らせ方。 */
  function notifyTestMessage(result, t) {
    return hasOwn(t.testResults, result) && result !== 'unknown' ? t.testResults[result] : fmt(t.testResults.unknown, { result: String(result) });
  }

  /** 届いたかどうかの記録の見せ方。 */
  function deliveryLabel(status, t) {
    return hasOwn(t.deliveryStatus, status) ? t.deliveryStatus[status] : String(status || '');
  }

  /** 「自分の報告」の絞り込み。報告した人が見ている人と同じか。 */
  function isMine(c, person) {
    return !!(c && person && c.reporter_ref === person);
  }

  /**
   * 一覧で「まだ終わっていない」側に置く状態か。語彙の statuses[].open を見る。
   * 語彙が読めない・知らない状態は、まだの側に置く（終わったものに紛れて見落とすより、上に出るほうがよい）。
   */
  function isOpenStatus(vocab, statusId) {
    const statuses = vocab && Array.isArray(vocab.statuses) ? vocab.statuses : [];
    for (let i = 0; i < statuses.length; i++) {
      const s = statuses[i];
      if (s && s.id === statusId) return s.terminal !== true;
    }
    return true;
  }

  /** 一覧を、まだのものと終わったものに分ける。それぞれの中の並びは受け取った順のまま。 */
  function splitByOpen(cases, vocab) {
    const open = [];
    const closed = [];
    (cases || []).forEach(function (c) {
      if (!c) return;
      (isOpenStatus(vocab, c.status) ? open : closed).push(c);
    });
    return { open: open, closed: closed };
  }

  /**
   * 未読の番号のうち、いま表に出していないもの。新しい番号から並べる。
   * shown は、絞り込みを通って表に出ている案件（たたんだ分も入る）。読み込んだ案件ではない（絞って隠れた分が抜ける）。
   */
  function unreadOutside(numbers, shown) {
    const inTable = {};
    (shown || []).forEach(function (c) { if (c) inTable[c.number] = true; });
    const seq = function (number) { return Number((/(\d+)$/.exec(number) || [])[1]) || 0; };
    return Array.from(numbers || [])
      .filter(function (n) { return typeof n === 'string' && n !== '' && !hasOwn(inTable, n); })
      .sort(function (a, b) { return seq(b) - seq(a); });
  }

  /** 一覧に出すものが無いときの文。kind は open（まだのもの）・mine（自分の報告）・list。more は続きが残っているか。 */
  function emptyListText(kind, more, t) {
    if (kind === 'open') return more ? t.openEmptyMore : t.openEmpty;
    if (kind === 'mine') return more ? t.listMineEmptyMore : t.listMineEmpty;
    return more ? t.listEmptyMore : t.listEmpty;
  }

  /** 終わった案件をたたんだ 1 行の文。語彙の終わりの状態の名前をつなぐ。 */
  function closedFoldLabel(vocab, count, t) {
    const statuses = vocab && Array.isArray(vocab.statuses) ? vocab.statuses : [];
    const labels = statuses
      .filter(function (s) { return s && s.terminal === true; })
      .map(function (s) { return typeof s.label === 'string' && s.label !== '' ? s.label : String(s.id); });
    return fmt(t.closedFold, { labels: labels.length ? labels.join('・') : t.closedFallback, n: count });
  }

  /** 受け付けてから何日たったか（利用者の暦の日で数える）。読めなければ null。 */
  function daysSince(value, now) {
    if (typeof value !== 'string' || value === '') return null;
    const d = new Date(value);
    const n = now instanceof Date ? now : new Date();
    if (isNaN(d.getTime()) || isNaN(n.getTime())) return null;
    const day = function (x) { return Date.UTC(x.getFullYear(), x.getMonth(), x.getDate()); };
    return Math.max(0, Math.round((day(n) - day(d)) / 86400000));
  }

  /** 「◯日前」。STALE_DAYS を超えたら old を立てる（色を変えて目に留める）。 */
  const STALE_DAYS = 7;
  function agoInfo(days, t) {
    if (days === null || days === undefined) return null;
    return { text: days <= 0 ? t.today : fmt(t.daysAgo, { n: days }), old: days > STALE_DAYS };
  }

  /** 日付を利用者の時刻で MM/DD に。読めなければ空。 */
  function formatMonthDay(value) {
    if (typeof value !== 'string' || value === '') return '';
    const d = new Date(value);
    if (isNaN(d.getTime())) return '';
    const p = function (n) { return String(n).padStart(2, '0'); };
    return p(d.getMonth() + 1) + '/' + p(d.getDate());
  }

  /**
   * 状態の色の分け方。台帳ごとに状態の名前は違うので、名前ではなく語彙の性質で決める。
   * 終わった → done、相手待ち → them、それ以外のまだ → us。
   */
  function statusTone(vocab, statusId) {
    const statuses = vocab && Array.isArray(vocab.statuses) ? vocab.statuses : [];
    for (let i = 0; i < statuses.length; i++) {
      const s = statuses[i];
      if (!s || s.id !== statusId) continue;
      if (s.terminal === true) return 'done';
      return s.waiting === 'them' ? 'them' : 'us';
    }
    return 'us';
  }

  /** 担当で絞る欄の選択肢。読み込んだ案件に出てくる担当（自分を除く）を並べる。 */
  function assigneeChoices(cases, person) {
    const seen = {};
    const out = [];
    (cases || []).forEach(function (c) {
      const ref = c && typeof c.assignee_ref === 'string' ? c.assignee_ref : '';
      if (ref === '' || ref === person || hasOwn(seen, ref)) return;
      seen[ref] = true;
      out.push(ref);
    });
    return out.sort();
  }

  /** 担当で絞る。'' は全部、'@me' は自分、'@none' はまだ誰も、'r:<識別子>' はその人。 */
  function passAssignee(c, value, person) {
    if (!value) return true;
    const ref = c && typeof c.assignee_ref === 'string' ? c.assignee_ref : '';
    if (value === '@me') return !!person && ref === person;
    if (value === '@none') return ref === '';
    if (value.indexOf('r:') === 0) return ref === value.slice(2);
    return true;
  }

  /**
   * 人の欄の見せ方。自分なら「自分」、名前の口が答えた名前があれば名前、無ければ識別子。
   * 識別子が空なら empty。
   */
  function personLabel(ref, names, person, t, empty) {
    if (typeof ref !== 'string' || ref === '') return empty;
    if (person && ref === person) return t.me;
    return names && hasOwn(names, ref) && typeof names[ref] === 'string' && names[ref] !== '' ? names[ref] : ref;
  }

  /**
   * 担当にする前に、打った識別子を確かめてもらうか。台帳は名簿を持たないので、打ち間違いでも受け付ける。
   * names は名前の口の答え。空の文字は「引けない」、鍵が無いのは口が無いか失敗したときで、確かめようが無いので止めない。
   */
  function assigneeNeedsCheck(ref, person, names) {
    return ref !== person && hasOwn(names, ref) && names[ref] === '';
  }

  /** 名前の口の 1 回の上限（中継の口の MaxNameRefs と同じ）。 */
  const NAME_REFS_MAX = 200;

  /**
   * 名前をまだ引いていない識別子を集める（報告した人・担当・返事を書いた人）。
   * known に載っているもの（引いた・引けなかった）は外す。並びは出てきた順。
   */
  function refsToName(cases, known) {
    const seen = {};
    const out = [];
    const take = function (ref) {
      if (typeof ref !== 'string' || ref === '' || ref.length > REF_MAX) return;
      if (hasOwn(seen, ref) || (known && hasOwn(known, ref))) return;
      seen[ref] = true;
      out.push(ref);
    };
    (cases || []).forEach(function (c) {
      if (!c) return;
      take(c.reporter_ref);
      take(c.assignee_ref);
      if (Array.isArray(c.replies)) c.replies.forEach(function (r) { if (r) take(r.author_ref); });
    });
    return out;
  }

  /** 受け取り先として https の URL らしいか（形だけ。許すかどうかは台帳が決める）。 */
  function looksLikeHttpsUrl(value) {
    return typeof value === 'string' && /^https:\/\/[^\s/?#]+[^\s]*$/i.test(value.trim());
  }

  /** 日時を利用者の時刻で YYYY-MM-DD HH:MM に。読めなければ空。 */
  function formatDateTime(value) {
    if (typeof value !== 'string' || value === '') return '';
    const d = new Date(value);
    if (isNaN(d.getTime())) return '';
    const p = function (n) { return String(n).padStart(2, '0'); };
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }

  /** バイト数の見せ方。 */
  function formatBytes(n) {
    const v = Number(n);
    if (!isFinite(v) || v < 0) return '';
    if (v < 1024) return Math.floor(v) + ' B';
    if (v < 1024 * 1024) return Math.round(v / 1024) + ' KB';
    return (Math.round((v / (1024 * 1024)) * 10) / 10) + ' MB';
  }

  const pure = {
    I18N: I18N,
    DEFAULT_LIMITS: DEFAULT_LIMITS,
    fmt: fmt,
    normalizeBase: normalizeBase,
    baseFromSrc: baseFromSrc,
    apiUrl: apiUrl,
    casePath: casePath,
    vocabChoices: vocabChoices,
    choicesWith: choicesWith,
    knownKinds: knownKinds,
    listQuery: listQuery,
    sameScreenQuery: sameScreenQuery,
    attachmentPath: attachmentPath,
    caseNumberFrom: caseNumberFrom,
    requestHeaders: requestHeaders,
    requestKind: requestKind,
    truncateTitle: truncateTitle,
    unreadBadgeText: unreadBadgeText,
    limitsFrom: limitsFrom,
    checkImages: checkImages,
    imageRejectMessage: imageRejectMessage,
    buildCasePayload: buildCasePayload,
    buildPatchBody: buildPatchBody,
    expectedFor: expectedFor,
    buildPeopleBody: buildPeopleBody,
    viewerKey: viewerKey,
    draftKey: draftKey,
    putDraft: putDraft,
    settleDraft: settleDraft,
    pickDraft: pickDraft,
    isDraftEmpty: isDraftEmpty,
    draftActionOnClose: draftActionOnClose,
    imagesLocked: imagesLocked,
    restorableChoice: restorableChoice,
    choiceGone: choiceGone,
    hasReplyDraft: hasReplyDraft,
    notifyStateText: notifyStateText,
    notifyFailedText: notifyFailedText,
    askStateText: askStateText,
    approvalReasonText: approvalReasonText,
    outcomeUnknown: outcomeUnknown,
    replyLanded: replyLanded,
    unsentStatus: unsentStatus,
    detailKeepable: detailKeepable,
    takesImages: takesImages,
    imageResendable: imageResendable,
    imageFailText: imageFailText,
    landedImages: landedImages,
    lastReplyAt: lastReplyAt,
    repliedMessage: repliedMessage,
    clipboardHasText: clipboardHasText,
    clipboardImages: clipboardImages,
    isEditableTarget: isEditableTarget,
    pasteDecision: pasteDecision,
    roleActions: roleActions,
    labelFor: labelFor,
    kindNeedsApproval: kindNeedsApproval,
    intakeKind: intakeKind,
    canChangeKind: canChangeKind,
    waitingLabel: waitingLabel,
    errorMessage: errorMessage,
    attachmentResultMessage: attachmentResultMessage,
    notifyTestMessage: notifyTestMessage,
    deliveryLabel: deliveryLabel,
    isMine: isMine,
    isOpenStatus: isOpenStatus,
    splitByOpen: splitByOpen,
    emptyListText: emptyListText,
    unreadOutside: unreadOutside,
    closedFoldLabel: closedFoldLabel,
    daysSince: daysSince,
    agoInfo: agoInfo,
    formatMonthDay: formatMonthDay,
    statusTone: statusTone,
    assigneeChoices: assigneeChoices,
    passAssignee: passAssignee,
    assigneeNeedsCheck: assigneeNeedsCheck,
    personLabel: personLabel,
    refsToName: refsToName,
    NAME_REFS_MAX: NAME_REFS_MAX,
    looksLikeHttpsUrl: looksLikeHttpsUrl,
    formatDateTime: formatDateTime,
    formatBytes: formatBytes,
  };

  if (typeof module !== 'undefined' && module && module.exports) module.exports = pure;
  if (typeof window === 'undefined' || typeof document === 'undefined') return;
  if (window.Issuepost) return; // 2 回読み込まれても、最初のものだけを使う

  // ---------------------------------------------------------------------------
  // ここから下はブラウザだけ
  // ---------------------------------------------------------------------------
  const t = I18N.ja;
  // 中継の口の場所は、**この部品を読み込んだ script 要素からだけ**取る。
  // ページの中のほかの script 要素から探すと、先に差し込まれた要素で送り先を変えられる。
  const BASE = (function detectBase() {
    const own = document.currentScript;
    if (!own) return '';
    if (own.hasAttribute('data-issuepost-base')) return normalizeBase(own.getAttribute('data-issuepost-base'));
    try {
      const u = new URL(own.src, location.href);
      return u.origin === location.origin ? baseFromSrc(u.pathname) : '';
    } catch (e) {
      return '';
    }
  })();

  /**
   * 中継の口へ 1 回送る。返すのは { ok, status, code, data, message }。投げない。
   * **転送（リダイレクト）は追わない。**ログインが切れてログイン画面へ飛ばされたものを、
   * 成功（200 の HTML）と取り違えないため。2xx でも JSON として読めなければ失敗にする。
   */
  async function api(method, path, opts) {
    const o = opts || {};
    const kind = requestKind(method, path, !!o.form);
    if (kind === 'invalid') {
      // 添付の口以外へ multipart を送る経路は作らない。作ってしまったら送らずに止める
      return { ok: false, status: 0, code: 'invalid_request', data: null, message: '' };
    }
    const init = {
      method: method,
      headers: requestHeaders(kind),
      credentials: 'same-origin',
      redirect: 'manual',
      cache: 'no-store',
    };
    if (kind === 'json' && o.json !== undefined) init.body = JSON.stringify(o.json);
    else if (kind === 'multipart') init.body = o.form;

    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    let timedOut = false;
    let timer = 0;
    if (controller) {
      init.signal = controller.signal;
      timer = setTimeout(function () { timedOut = true; controller.abort(); }, o.timeout || REQUEST_TIMEOUT_MS);
    }
    try {
      const res = await fetch(apiUrl(BASE, path, o.query), init);
      if (res.type === 'opaqueredirect' || (res.status >= 300 && res.status < 400)) {
        return { ok: false, status: res.status, code: 'redirected', data: null, message: '' };
      }
      const text = res.status === 204 ? '' : await res.text();
      let data = null;
      let parsed = true;
      if (text !== '') {
        try { data = JSON.parse(text); } catch (e) { parsed = false; }
      }
      if (res.ok) {
        if (!parsed) return { ok: false, status: res.status, code: 'bad_response', data: null, message: '' };
        return { ok: true, status: res.status, code: '', data: data, message: '' };
      }
      const code = data && typeof data.error === 'string' ? data.error : '';
      if (STALE_VOCAB.indexOf(code) >= 0) vocabPromise = null;
      return {
        ok: false,
        status: res.status,
        code: code,
        data: null,
        message: data && typeof data.message === 'string' ? data.message : '',
      };
    } catch (e) {
      return { ok: false, status: 0, code: timedOut ? 'timeout' : 'network', data: null, message: '' };
    } finally {
      if (timer) clearTimeout(timer);
    }
  }

  // 語彙は設定から来るので、画面を開いている間 1 回だけ読む。失敗は覚えない（次に開いたとき読み直す）。
  // 台帳が「一覧に無い値」と断ったら、設定が変わっている。覚えた語彙を捨て、次に開く窓に読み直させる。
  const STALE_VOCAB = ['unknown_kind', 'unknown_category', 'unknown_status', 'unknown_approval_state'];
  let vocabPromise = null;
  function loadVocab() {
    if (!vocabPromise) {
      vocabPromise = api('GET', '/v1/vocab', { query: { lang: 'ja' } }).then(function (res) {
        if (res.ok && res.data && Array.isArray(res.data.kinds)) return res.data;
        vocabPromise = null;
        throw res.ok ? { ok: false, status: res.status, code: 'bad_response' } : res;
      });
    }
    return vocabPromise;
  }

  // 見ている人と役割は、窓を開くたびに読む。ページを読み直さずにログインし直すアプリでも、
  // 前の人の役割や「自分の報告」を出さないため。
  function loadMe() {
    return api('GET', '/v1/people/me').then(function (res) {
      if (res.ok && res.data && typeof res.data === 'object') return res.data;
      throw res.ok ? { ok: false, status: res.status, code: 'bad_response' } : res;
    });
  }

  /**
   * 識別子の名前を、アプリの名前の口（GET /v1/names）で引いて names へ足す。
   * 引けなかった識別子は空の文字で覚え、同じ窓の中で何度も聞かない。
   * 口が無い（404）なら、その窓の中ではもう聞かない（識別子のまま出す）。失敗しても画面は止めない。
   */
  async function loadNames(refs, state) {
    if (state.off || !refs.length) return false;
    let changed = false;
    for (let i = 0; i < refs.length; i += NAME_REFS_MAX) {
      const chunk = refs.slice(i, i + NAME_REFS_MAX);
      const res = await api('GET', '/v1/names', { query: { refs: chunk.join(',') } });
      if (!res.ok) {
        if (res.status === 404) state.off = true;
        return changed;
      }
      const got = res.data && res.data.names && typeof res.data.names === 'object' ? res.data.names : {};
      chunk.forEach(function (ref) {
        state.names[ref] = hasOwn(got, ref) && typeof got[ref] === 'string' ? got[ref] : '';
      });
      changed = true;
    }
    return changed;
  }

  function loadUnread() {
    return api('GET', '/v1/people/me/unread').then(function (res) {
      if (res.ok && res.data && typeof res.data === 'object') return res.data;
      throw res.ok ? { ok: false, status: res.status, code: 'bad_response' } : res;
    });
  }

  // ---------------------------------------------------------------------------
  // DOM の組み立て。**innerHTML は使わない。**文字はすべて textContent か文字のノード。
  // ---------------------------------------------------------------------------
  const PROPS = { value: 1, checked: 1, disabled: 1, selected: 1, hidden: 1, readOnly: 1 };
  let idSeq = 0;
  function uid(prefix) {
    idSeq += 1;
    return 'issuepost-' + prefix + '-' + idSeq;
  }

  function add(parent, child) {
    if (child === null || child === undefined || child === false) return;
    if (Array.isArray(child)) {
      child.forEach(function (c) { add(parent, c); });
      return;
    }
    parent.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
  }

  function h(tag, attrs) {
    const el = document.createElement(tag);
    const props = [];
    if (attrs) {
      Object.keys(attrs).forEach(function (key) {
        const v = attrs[key];
        if (v === null || v === undefined) return;
        if (key === 'text') { el.textContent = String(v); return; }
        if (key === 'class') { el.className = String(v); return; }
        if (key.slice(0, 2) === 'on' && typeof v === 'function') { el.addEventListener(key.slice(2), v); return; }
        if (hasOwn(PROPS, key)) { props.push([key, v]); return; }
        if (v === false) return;
        el.setAttribute(key, v === true ? '' : String(v));
      });
    }
    for (let i = 2; i < arguments.length; i++) add(el, arguments[i]);
    props.forEach(function (p) { el[p[0]] = p[1]; });
    return el;
  }

  function button(text, opts) {
    const o = opts || {};
    return h('button', {
      type: 'button',
      class: 'issuepost-btn' + (o.primary ? ' issuepost-btn-primary' : '') + (o.small ? ' issuepost-btn-small' : ''),
      text: text,
      onclick: o.onclick,
      disabled: o.disabled ? true : null,
      'aria-label': o.label || null,
    });
  }

  /** 知らせの欄。失敗は assertive、それ以外は polite で読み上げる。 */
  function messageArea() {
    return h('div', { class: 'issuepost-msg', role: 'status', 'aria-live': 'polite', hidden: true });
  }

  function showMsg(area, lines, kind) {
    const list = (Array.isArray(lines) ? lines : [lines]).filter(function (s) { return typeof s === 'string' && s !== ''; });
    area.setAttribute('aria-live', kind === 'error' ? 'assertive' : 'polite');
    area.className = 'issuepost-msg' + (kind ? ' issuepost-msg-' + kind : '');
    area.textContent = '';
    list.forEach(function (s) { area.appendChild(h('p', { text: s })); });
    area.hidden = list.length === 0;
  }

  function field(labelText, control, opts) {
    const o = opts || {};
    const label = h('label', { class: 'issuepost-label', for: control.id }, labelText,
      o.required ? h('span', { class: 'issuepost-req', text: t.required }) : null);
    return h('div', { class: 'issuepost-field' }, label, control, o.hint ? h('p', { class: 'issuepost-note', text: o.hint }) : null);
  }

  // ---------------------------------------------------------------------------
  // 窓（1 度に 1 枚だけ）
  // ---------------------------------------------------------------------------
  const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';
  let current = null;
  // 書きかけ。鍵は draftKey(画面 ID)、値は書いた人ごとの書きかけの並び。ページの記憶の中だけに持つ
  const drafts = new Map();
  function draftsOn(key) { return drafts.get(key) || []; }

  /** 書きかけを取り出す（戻した・捨てた）。戻した窓が閉じるときに、いまの中身で入れ直す。 */
  function takeDraft(key, draft) {
    const rest = draftsOn(key).filter(function (x) { return x !== draft; });
    if (rest.length > 0) drafts.set(key, rest);
    else drafts.delete(key);
  }

  /** 書きかけを持っておく。書いた人がまだ分からなければ owner は空のまま入れ、who が答えたら決める。 */
  function keepDraft(key, draft, who) {
    drafts.set(key, putDraft(draftsOn(key), draft));
    if (draft.owner !== '') return;
    draft.ready = who.then(function (owner) { settleDraft(draftsOn(key), draft, owner); });
  }
  // 運営側の、まだ送っていない返事。鍵は人と案件の番号。一覧へ戻っても窓を閉じても残し、送れたら捨てる
  const replyDrafts = new Map();

  // headExtras は見出しの右（× の左）に並べるもの。無ければ題名と × だけ
  function createDialog(title, variant, headExtras) {
    if (current) {
      if (current.busy) {
        current.dialog.focus();
        return null;
      }
      closeDialog();
    }
    const opener = document.activeElement;
    const titleId = uid('title');
    const closeBtn = h('button', { type: 'button', class: 'issuepost-icon-btn', 'aria-label': t.close, text: '×' });
    const body = h('div', { class: 'issuepost-dialog-body' });
    // 結果の知らせ。本文と一緒に流れて見えなくならないよう、本文とボタンのあいだに置いて動かさない
    const notice = h('div', { class: 'issuepost-dialog-notice' });
    const footer = h('div', { class: 'issuepost-dialog-foot' });
    const head = h('div', { class: 'issuepost-dialog-head' }, h('h2', { id: titleId, class: 'issuepost-title', text: title }));
    (Array.isArray(headExtras) ? headExtras : []).forEach(function (el) { if (el) head.appendChild(el); });
    head.appendChild(closeBtn);
    const dialog = h('div', {
      class: 'issuepost-dialog issuepost-dialog-' + variant,
      role: 'dialog',
      'aria-modal': 'true',
      'aria-labelledby': titleId,
      tabindex: '-1',
    },
    head,
    body,
    notice,
    footer);
    const root = h('div', { class: 'issuepost issuepost-layer' }, h('div', { class: 'issuepost-backdrop' }), dialog);
    const d = { root: root, dialog: dialog, body: body, notice: notice, footer: footer, closeBtn: closeBtn, opener: opener, busy: false, sending: false, unsaved: null, cleanups: [] };

    // 窓を開いているあいだにページを離れると、書いたものが消える（端末には残さない）。失う物があるときだけ確かめを出す。
    // 閉じたあとまで受けると、アプリのふつうの画面の移動まで止めてしまう
    const onLeave = function (e) {
      if (current !== d || !(d.sending || (d.unsaved && d.unsaved()))) return;
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', onLeave);
    d.cleanups.push(function () { window.removeEventListener('beforeunload', onLeave); });

    closeBtn.addEventListener('click', function () { closeDialog(); });
    root.addEventListener('keydown', function (e) { onDialogKeydown(d, e); });
    // 背景を押したあとなどで、フォーカスが窓の外（ページの本体）にあるときの Esc も受ける。
    // 窓の中で起きたキーは上で受けている。撮っているあいだは窓を隠しているので閉じない
    const onOutsideEsc = function (e) {
      if (current !== d || root.contains(e.target) || !isEscape(e) || root.classList.contains('issuepost-capturing')) return;
      onDialogKeydown(d, e);
    };
    document.addEventListener('keydown', onOutsideEsc);
    d.cleanups.push(function () { document.removeEventListener('keydown', onOutsideEsc); });
    // 窓の外へ移ったフォーカスは窓へ戻す（背景はこの間触れない）
    const onFocusIn = function (e) {
      if (current === d && !root.contains(e.target)) d.dialog.focus();
    };
    document.addEventListener('focusin', onFocusIn);
    d.cleanups.push(function () { document.removeEventListener('focusin', onFocusIn); });

    document.body.appendChild(root);
    current = d;
    return d;
  }

  function setBusy(d, busy) {
    d.busy = busy;
    d.closeBtn.disabled = busy;
    if (busy) d.dialog.setAttribute('aria-busy', 'true');
    else d.dialog.removeAttribute('aria-busy');
  }

  /** フォーカスが窓の中のどこにも当たっていないか（止めたり消えたりした要素からは、ページの本体へ落ちる）。 */
  function focusLost(d) {
    const a = document.activeElement;
    return !a || a === d.dialog || !d.dialog.contains(a);
  }

  /**
   * 送っている間は窓の操作を止める。止める前から止まっていたものは、戻すときも止めたまま。
   * 止めると、押したばかりのボタンからフォーカスが落ちる。戻すときに、ほかへ移していなければ元の場所へ返す。
   */
  function lockControls(d, locked) {
    if (locked && !d.busy) d.lockFocus = focusLost(d) ? null : document.activeElement;
    const els = d.dialog.querySelectorAll('input, select, textarea, button');
    Array.prototype.forEach.call(els, function (el) {
      if (el === d.closeBtn) return;
      if (locked) {
        if (!el.disabled) {
          el.disabled = true;
          el.setAttribute('data-issuepost-locked', '');
        }
      } else if (el.hasAttribute('data-issuepost-locked')) {
        el.disabled = false;
        el.removeAttribute('data-issuepost-locked');
      }
    });
    setBusy(d, locked);
    if (locked) return;
    const back = d.lockFocus;
    d.lockFocus = null;
    if (back && current === d && focusLost(d) && d.dialog.contains(back) && !back.disabled && back.offsetParent !== null) {
      back.focus({ preventScroll: true });
    }
  }

  function closeDialog() {
    const d = current;
    if (!d || d.busy) return;
    current = null;
    d.cleanups.forEach(function (fn) {
      try { fn(); } catch (e) { /* 片付けの失敗で閉じるのを止めない */ }
    });
    if (d.root.parentNode) d.root.parentNode.removeChild(d.root);
    if (d.opener && typeof d.opener.focus === 'function' && document.documentElement.contains(d.opener)) d.opener.focus();
    refreshBadges();
  }

  function isEscape(e) {
    return e.key === 'Escape' || e.key === 'Esc';
  }

  function onDialogKeydown(d, e) {
    if (isEscape(e)) {
      if (e.isComposing || e.defaultPrevented) return; // 変換をやめるための Esc と、アプリが使い終えた Esc
      e.preventDefault();
      e.stopPropagation();
      if (!d.busy) closeDialog();
      return;
    }
    if (e.key !== 'Tab') return;
    const items = Array.prototype.filter.call(d.dialog.querySelectorAll(FOCUSABLE), function (el) {
      return el.offsetParent !== null || el === document.activeElement;
    });
    if (items.length === 0) {
      e.preventDefault();
      d.dialog.focus();
      return;
    }
    const first = items[0];
    const last = items[items.length - 1];
    const active = document.activeElement;
    if (e.shiftKey && (active === first || active === d.dialog)) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault();
      first.focus();
    }
  }

  function guard(promise) {
    promise.catch(function (e) {
      if (window.console && typeof window.console.error === 'function') window.console.error('issuepost:', e);
    });
  }

  // ---------------------------------------------------------------------------
  // 報告の窓
  // ---------------------------------------------------------------------------
  function canCapture() {
    return !!(navigator.mediaDevices && typeof navigator.mediaDevices.getDisplayMedia === 'function');
  }

  function delay(ms) {
    return new Promise(function (resolve) { setTimeout(resolve, ms); });
  }

  /** 画面の共有から 1 コマを絵にする。png が上限を超えるときは jpeg にする。 */
  function grabFrame(stream, maxBytes) {
    return new Promise(function (resolve, reject) {
      const video = document.createElement('video');
      video.muted = true;
      video.playsInline = true;
      video.srcObject = stream;
      const giveUp = setTimeout(function () { reject(new Error('frame timeout')); }, 10000);
      video.onloadedmetadata = function () {
        video.play().then(function () {
          // 窓を隠したあとの画面が届くまで少し待つ
          return delay(300);
        }).then(function () {
          const canvas = document.createElement('canvas');
          canvas.width = video.videoWidth;
          canvas.height = video.videoHeight;
          const ctx = canvas.getContext('2d');
          if (!ctx || !canvas.width || !canvas.height) throw new Error('no frame');
          ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
          canvas.toBlob(function (png) {
            if (png && png.size <= maxBytes) {
              clearTimeout(giveUp);
              resolve(png);
              return;
            }
            canvas.toBlob(function (jpeg) {
              clearTimeout(giveUp);
              if (jpeg) resolve(jpeg);
              else reject(new Error('encode failed'));
            }, 'image/jpeg', 0.85);
          }, 'image/png');
        }).catch(function (err) {
          clearTimeout(giveUp);
          reject(err);
        });
      };
    });
  }

  function stamp() {
    const d = new Date();
    const p = function (n) { return String(n).padStart(2, '0'); };
    return d.getFullYear() + p(d.getMonth() + 1) + p(d.getDate()) + '-' + p(d.getHours()) + p(d.getMinutes()) + p(d.getSeconds());
  }

  function blobToFile(blob, name) {
    try {
      return new File([blob], name, { type: blob.type });
    } catch (e) {
      blob.name = name;
      return blob;
    }
  }

  function fileNameFor(file, index) {
    if (file && typeof file.name === 'string' && file.name !== '') return file.name;
    const ext = file && file.type === 'image/jpeg' ? 'jpg' : (file && file.type === 'image/webp' ? 'webp' : 'png');
    return 'image-' + (index + 1) + '.' + ext;
  }

  function openReport(options) {
    const o = options && typeof options === 'object' ? options : {};
    // 書く窓からも、これまでの案件の一覧へ移れる（前は送ったあとにしか出なかった）。
    // × と同じ閉じ方なので、書きかけは残る。送っている間は lockControls が止める
    const listLink = h('button', { type: 'button', class: 'issuepost-btn issuepost-btn-small issuepost-head-link', text: t.headList });
    const d = createDialog(t.reportTitle, 'report', [listLink]);
    if (!d) return Promise.resolve();
    listLink.addEventListener('click', function () { closeDialog(); guard(openListDialog()); });
    let limits = limitsFrom(null);
    // failed は送れなかった画像、landed は送れた添付の id（送ったあとに使う）
    const state = { files: [], sent: false, failed: [], landed: [] };
    const urls = new Map();
    const features = Array.isArray(o.featureIds)
      ? o.featureIds.filter(function (f) { return f && typeof f.id === 'string' && f.id !== ''; })
      : [];
    // 見ている人。窓を開くたびに 1 回だけ読み、書きかけの持ち主と「自分の報告」の両方に使う
    let viewer = '';
    function readMe() {
      const ready = loadMe();
      ready.then(function (me) { viewer = viewerKey(me); }, function () { /* 使う側が理由を出す */ });
      return ready;
    }
    let meReady = readMe();
    // 同じ画面の書きかけ。だれが見ているかを確かめるまでは戻さず、欄も止めておく（checking）
    const key = draftKey(o.screenId);
    let saved = null; // この窓に戻した書きかけ
    let checking = draftsOn(key).length > 0;
    let vocabNow = null;
    function imagesClosed() { return imagesLocked({ busy: d.busy, sent: state.sent, checking: checking }); }

    // 同じ画面の、まだ終わっていない案件
    const sameHeadingId = uid('same');
    const sameList = h('ul', { class: 'issuepost-same-list' });
    const sameMsg = messageArea();
    const same = h('section', { class: 'issuepost-same', 'aria-labelledby': sameHeadingId, hidden: true },
      h('h3', { id: sameHeadingId, class: 'issuepost-subtitle', text: t.sameTitle }),
      h('p', { class: 'issuepost-note', text: t.sameHint }),
      sameList,
      sameMsg);

    // 書く欄
    const kindSelect = h('select', { id: uid('kind'), class: 'issuepost-input', 'aria-required': 'true', disabled: true },
      h('option', { value: '', text: t.loading }));
    const kindField = field(t.kindLabel, kindSelect, { required: true });
    kindField.hidden = o.askKind === false;
    const intakeNote = h('p', { class: 'issuepost-note issuepost-intake-note', text: t.intakeNote, hidden: o.askKind !== false });
    const titleInput = h('input', {
      id: uid('title-input'), class: 'issuepost-input', type: 'text', maxlength: String(TITLE_MAX),
      autocomplete: 'off', 'aria-required': 'true',
    });
    const bodyInput = h('textarea', { id: uid('body'), class: 'issuepost-input issuepost-textarea', rows: '6', placeholder: o.askKind === false ? t.intakeBodyHint : t.bodyHint });
    // 区分。語彙に無ければ欄ごと出さない
    const categorySelect = h('select', { id: uid('category'), class: 'issuepost-input', 'aria-required': 'true' });
    const categoryField = field(t.categoryLabel, categorySelect, { required: true });
    categoryField.hidden = true;
    let featureSelect = null;
    if (features.length > 0) {
      featureSelect = h('select', { id: uid('feature'), class: 'issuepost-input' },
        h('option', { value: '', text: t.featureNone }),
        features.map(function (f) {
          return h('option', { value: f.id, text: typeof f.label === 'string' && f.label !== '' ? f.label : f.id });
        }));
    }

    // 画像
    const fileInput = h('input', { type: 'file', accept: DEFAULT_LIMITS.types.join(','), multiple: true, hidden: true, tabindex: '-1' });
    const dropBtn = h('button', { type: 'button', class: 'issuepost-drop' },
      h('span', { class: 'issuepost-drop-main', text: t.dropZone }),
      h('span', { class: 'issuepost-drop-sub', text: t.pasteHint }));
    const thumbs = h('ul', { class: 'issuepost-thumbs' });
    const countEl = h('span', { class: 'issuepost-count' });
    const ruleEl = h('p', { class: 'issuepost-note' });
    const imageMsg = messageArea();
    const captureBtn = canCapture() ? button(t.capture, { small: true }) : null;
    const captureNote = captureBtn ? null : h('p', { class: 'issuepost-note', text: t.captureUnsupported });
    const imagesHeadingId = uid('images');
    const images = h('div', { class: 'issuepost-images', role: 'group', 'aria-labelledby': imagesHeadingId },
      h('div', { class: 'issuepost-images-head' },
        h('span', { id: imagesHeadingId, class: 'issuepost-label', text: t.imagesLabel }), countEl),
      dropBtn, fileInput, ruleEl, thumbs,
      h('div', { class: 'issuepost-capture-row' }, captureBtn, captureNote),
      imageMsg);

    const formMsg = messageArea();
    const draftMsg = messageArea(); // 書きかけについての知らせ。送った結果とは分ける
    const form = h('div', { class: 'issuepost-form' },
      intakeNote,
      kindField,
      categoryField,
      field(t.titleLabel, titleInput, { required: true }),
      field(t.bodyLabel, bodyInput),
      featureSelect ? field(t.featureLabel, featureSelect) : null,
      images);

    const sendBtn = button(t.send, { primary: true, disabled: true });
    // 「やめる」だけが書きかけを捨てる。×・Escape で閉じたときは持っておく
    const cancelBtn = button(t.cancel, {
      onclick: function () {
        d.closeReason = 'cancel';
        closeDialog();
      },
    });

    add(d.body, [h('div', { class: 'issuepost-top-note' }, draftMsg), same, form]);
    add(d.notice, formMsg);
    add(d.footer, [cancelBtn, sendBtn]);

    /** 書ける・送れるを決めるのはここだけ。確かめが済み、種別の一覧が読めたら送れる。 */
    function refreshControls() {
      const kindsReady = !!vocabNow && !checking;
      [titleInput, bodyInput, categorySelect, featureSelect, dropBtn, captureBtn].forEach(function (el) { if (el) el.disabled = checking; });
      kindSelect.disabled = !kindsReady;
      sendBtn.disabled = !kindsReady || kindSelect.options.length === 0;
    }

    // いまの欄の中身。種別と区分は、一覧が読めていない・選び直していないときは、前に選んでいた値をそのまま持つ
    function written() {
      return {
        owner: viewer,
        kind: kindSelect.disabled || !kindSelect.value ? (saved ? saved.kind : '') : kindSelect.value,
        category: categorySelect.value || (saved ? saved.category : ''),
        title: titleInput.value,
        body: bodyInput.value,
        feature: featureSelect ? featureSelect.value : (saved ? saved.feature : ''),
        files: state.files.slice(),
      };
    }

    // いまページを離れると失う物があるか。呼ぶ側の初期値のままなら無い。戻した書きかけと、確かめている途中の
    // 書きかけは、初期値と比べずに「ある」とする
    let given = { title: '', body: '' };
    d.unsaved = function () {
      if (state.sent) return state.failed.some(function (x) { return imageResendable(x.res, vocabNow); });
      if (checking) return true;
      const now = written();
      if (isDraftEmpty(now)) return false;
      return !!saved || now.files.length > 0 || now.feature !== '' || now.title !== given.title || now.body !== given.body;
    };

    /** 欄を使えるようにする。draft があれば戻し、無ければ呼ぶ側の初期値を入れる。 */
    function startWriting(draft) {
      checking = false;
      saved = draft;
      if (draft) {
        takeDraft(key, draft);
        state.files = draft.files.slice();
        titleInput.value = typeof draft.title === 'string' ? draft.title : '';
        bodyInput.value = typeof draft.body === 'string' ? draft.body : '';
        if (featureSelect) featureSelect.value = restorableChoice(draft.feature, features.map(function (f) { return f.id; }));
      } else {
        // 書きかけが無いときだけ、呼ぶ側が渡した初期値を入れる（例: エラーの表示から開いたときの番号）。
        // 書きかけを上書きしない。人が書いた文を、呼ぶ側の値で消さない。
        if (typeof o.title === 'string') titleInput.value = o.title.slice(0, TITLE_MAX);
        if (typeof o.body === 'string') bodyInput.value = o.body;
        given = { title: titleInput.value, body: bodyInput.value };
      }
      if (vocabNow) fillChoices(vocabNow);
      refreshControls();
      if (state.files.length > 0) renderThumbs();
      else renderLimits();
      // 同じ人の分がまだ残っていれば、そのことも出す（1 度に戻すのは 1 件だけ）
      const more = draft && pickDraft(draftsOn(key), viewer).own;
      showMsg(draftMsg, draft ? [t.draftRestored].concat(more ? [t.draftMore] : []) : '');
      if (focusLost(d)) titleInput.focus();
    }

    /** 書きかけがある窓の始め方。見ている人を読み、本人の分なら戻す。だれのか分からない分は、中身を見せずに聞く。 */
    async function checkDrafts() {
      showMsg(draftMsg, t.draftChecking);
      if (focusLost(d)) d.dialog.focus();
      try {
        await meReady;
        // 閉じたばかりの窓の持ち主を、まだ読んでいるところなら待つ
        await Promise.all(draftsOn(key).map(function (x) { return x.ready; }));
      } catch (err) {
        if (current !== d) return;
        showMsg(draftMsg, [t.draftCheckFailed, errorMessage(err, t), t.draftCheckKept], 'error');
        draftMsg.appendChild(button(t.retry, {
          small: true,
          onclick: function () {
            meReady = readMe();
            guard(checkDrafts());
          },
        }));
        // 見ている人を読めないあいだも、書いて送れるようにする。前の分は残る
        draftMsg.appendChild(button(t.draftNew, { small: true, onclick: function () { startWriting(null); } }));
        return;
      }
      if (current === d) chooseDraft();
    }

    function chooseDraft() {
      const found = pickDraft(draftsOn(key), viewer);
      if (found.own || !found.doubtful) {
        startWriting(found.own);
        return;
      }
      showMsg(draftMsg, t.draftDoubtful);
      draftMsg.appendChild(h('div', { class: 'issuepost-inline' },
        button(t.draftMine, { small: true, onclick: function () { startWriting(found.doubtful); } }),
        button(t.draftDrop, {
          small: true,
          onclick: function () {
            takeDraft(key, found.doubtful);
            chooseDraft();
          },
        }),
        button(t.draftNew, { small: true, onclick: function () { startWriting(null); } })));
      if (focusLost(d)) d.dialog.focus();
    }

    d.cleanups.push(function () {
      // 捨てるときも何もしない。戻した分は、もう取り出してある
      if (draftActionOnClose(d.closeReason, state.sent, checking) !== 'keep') return;
      const draft = written();
      if (isDraftEmpty(draft)) return;
      // だれが書いたかをまだ読めていなければ、いま（閉じるとき）もう 1 回読んで決める
      const name = function (ready) { return ready.then(viewerKey, function () { return ''; }); };
      keepDraft(key, draft, viewer ? null : Promise.all([name(meReady), name(loadMe())]).then(function (r) { return r[0] || r[1]; }));
    });

    function renderLimits() {
      ruleEl.textContent = fmt(t.imagesRule, { mb: Math.floor(limits.maxFileBytes / (1024 * 1024)), max: limits.maxFiles });
      countEl.textContent = fmt(t.imagesCount, { n: state.files.length, max: limits.maxFiles });
    }

    // 縮小表示は data: で出す。blob: は、置いた画面の CSP の img-src が許していないことがある。
    function showThumb(img, file) {
      if (urls.has(file)) {
        img.src = urls.get(file);
        return;
      }
      const reader = new FileReader();
      reader.onload = function () {
        if (!state.files.includes(file)) return; // 読んでいるあいだに外された
        urls.set(file, reader.result);
        img.src = reader.result;
      };
      reader.readAsDataURL(file);
    }

    function renderThumbs() {
      thumbs.textContent = '';
      state.files.forEach(function (file, i) {
        const n = i + 1;
        const img = h('img', { alt: fmt(t.thumbAlt, { i: n }) });
        showThumb(img, file);
        thumbs.appendChild(h('li', { class: 'issuepost-thumb' },
          img,
          h('button', {
            type: 'button',
            class: 'issuepost-thumb-remove',
            'aria-label': fmt(t.removeImage, { i: n }),
            text: '×',
            onclick: function () { removeFile(file); },
          })));
      });
      renderLimits();
    }

    function addFiles(list) {
      if (imagesClosed()) return;
      const res = checkImages(list, state.files.length, limits);
      res.accepted.forEach(function (f) { state.files.push(f); });
      if (res.accepted.length > 0) renderThumbs();
      const lines = [];
      if (res.accepted.length > 0) lines.push(fmt(t.imagesAdded, { n: res.accepted.length }));
      const rejected = imageRejectMessage(res.rejected, limits, t);
      if (rejected) lines.push(rejected);
      showMsg(imageMsg, lines, res.rejected.length > 0 ? 'error' : null);
    }

    function removeFile(file) {
      const index = state.files.indexOf(file);
      if (index < 0 || d.busy || state.sent) return;
      state.files.splice(index, 1);
      urls.delete(file);
      renderThumbs();
      showMsg(imageMsg, '');
      const removes = thumbs.querySelectorAll('.issuepost-thumb-remove');
      const next = removes[Math.min(index, removes.length - 1)];
      (next || dropBtn).focus();
    }

    d.cleanups.push(function () {
      urls.clear();
    });

    dropBtn.addEventListener('click', function () { fileInput.click(); });
    fileInput.addEventListener('change', function () {
      addFiles(Array.from(fileInput.files || []));
      fileInput.value = '';
    });

    // 貼り付け: 窓のどこを選んでいても画像が付く。文字の欄への文字の貼り付けはそのまま通す。
    const onPaste = function (e) {
      if (current !== d || imagesClosed()) return;
      const target = e.target;
      const inside = target === document.body || target === document.documentElement || target === document || d.root.contains(target);
      if (!inside) return;
      const files = clipboardImages(e.clipboardData);
      const decision = pasteDecision({
        imageCount: files.length,
        hasText: clipboardHasText(e.clipboardData),
        targetEditable: isEditableTarget(target),
      });
      if (decision.preventDefault) e.preventDefault();
      if (decision.attach) addFiles(files);
    };
    document.addEventListener('paste', onPaste);
    d.cleanups.push(function () { document.removeEventListener('paste', onPaste); });

    // ドラッグ: 持ってきている間は枠の色を変える。窓の外（背景）へ落としても、ページを離れずに付く。
    let dragDepth = 0;
    const carriesFiles = function (e) {
      return !!(e.dataTransfer && Array.from(e.dataTransfer.types || []).indexOf('Files') >= 0);
    };
    d.root.addEventListener('dragenter', function (e) {
      if (!carriesFiles(e)) return;
      e.preventDefault();
      if (imagesClosed()) return;
      dragDepth += 1;
      d.dialog.classList.add('issuepost-dragging');
    });
    d.root.addEventListener('dragover', function (e) {
      if (!carriesFiles(e)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = imagesClosed() ? 'none' : 'copy';
    });
    d.root.addEventListener('dragleave', function (e) {
      if (!carriesFiles(e)) return;
      dragDepth = Math.max(0, dragDepth - 1);
      if (dragDepth === 0) d.dialog.classList.remove('issuepost-dragging');
    });
    d.root.addEventListener('drop', function (e) {
      if (!carriesFiles(e)) return;
      e.preventDefault();
      dragDepth = 0;
      d.dialog.classList.remove('issuepost-dragging');
      addFiles(Array.from(e.dataTransfer.files || []));
    });

    // この画面を撮る: 撮る間は窓を隠し、終わったら戻す
    if (captureBtn) {
      captureBtn.addEventListener('click', function () { guard(capture()); });
    }
    async function capture() {
      if (imagesClosed()) return;
      if (state.files.length >= limits.maxFiles) {
        showMsg(imageMsg, fmt(t.rejectCount, { n: 1, max: limits.maxFiles }), 'error');
        return;
      }
      showMsg(imageMsg, t.capturing);
      d.root.classList.add('issuepost-capturing');
      let stream = null;
      try {
        stream = await navigator.mediaDevices.getDisplayMedia({ video: true, preferCurrentTab: true });
        const blob = await grabFrame(stream, limits.maxFileBytes);
        const ext = blob.type === 'image/jpeg' ? 'jpg' : 'png';
        addFiles([blobToFile(blob, 'screen-' + stamp() + '.' + ext)]);
      } catch (err) {
        showMsg(imageMsg, err && err.name === 'NotAllowedError' ? t.captureCancelled : t.captureFailed, err && err.name === 'NotAllowedError' ? null : 'error');
      } finally {
        if (stream) stream.getTracks().forEach(function (track) { track.stop(); });
        d.root.classList.remove('issuepost-capturing');
        if (current === d) captureBtn.focus();
      }
    }

    // 送る
    sendBtn.addEventListener('click', function () { guard(submit()); });
    async function submit() {
      if (d.busy || state.sent || checking) return;
      showMsg(formMsg, '');
      const kind = kindSelect.value;
      const title = titleInput.value.trim();
      if (!kind) {
        showMsg(formMsg, t.kindMissing, 'error');
        kindSelect.focus();
        return;
      }
      if (!title) {
        titleInput.setAttribute('aria-invalid', 'true');
        showMsg(formMsg, t.titleMissing, 'error');
        titleInput.focus();
        return;
      }
      titleInput.removeAttribute('aria-invalid');
      if (!categoryField.hidden && !categorySelect.value) {
        showMsg(formMsg, t.categoryMissing, 'error');
        categorySelect.focus();
        return;
      }

      const payload = buildCasePayload(
        { kind: kind, title: title, body: bodyInput.value, category: categorySelect.value },
        {
          screenId: typeof o.screenId === 'string' ? o.screenId : '',
          featureId: featureSelect ? featureSelect.value : '',
          environment: typeof o.environment === 'string' ? o.environment : '',
          version: typeof o.version === 'string' ? o.version : '',
          url: typeof o.url === 'string' ? o.url : String(location.href).split(/[?#]/)[0],
        });

      d.sending = true;
      try {
        await sendReport(payload);
      } finally {
        d.sending = false;
      }
    }

    async function sendReport(payload) {
      lockControls(d, true);
      showMsg(formMsg, t.sending);
      const res = await api('POST', '/v1/cases', { json: payload });
      const number = res.ok && res.data && typeof res.data.number === 'string' ? res.data.number : '';
      if (!number) {
        // **番号が無ければ、受け付けたとは出さない。**書いた文も画像も窓に残す。預からない。
        lockControls(d, false);
        const unknown = res.ok || outcomeUnknown(res);
        const reason = res.ok ? t.errors.bad_response : errorMessage(res, t);
        showMsg(formMsg, unknown ? [reason, t.sendUnknown, t.textKept] : [t.sendFailed, reason, t.textKept], 'error');
        return;
      }

      // 案件は受け付けられた。閉じても書きかけに残さない（残すと、同じことを 2 件送らせることになる）
      state.sent = true;
      state.failed = await sendImages(number, state.files.map(function (file, i) { return { file: file, name: fileNameFor(file, i) }; }));
      lockControls(d, false); // 見出しの「これまでの一覧」も、また押せるようにする
      showDone(number);
    }

    /** 画像を 1 枚ずつ送る。送れなかったものを、応答（res）を付けて返す。 */
    async function sendImages(number, items) {
      const failed = [];
      for (let i = 0; i < items.length; i++) {
        showMsg(formMsg, fmt(t.sendingImages, { i: i + 1, n: items.length }));
        const fd = new FormData();
        fd.append('file', items[i].file, items[i].name);
        const r = await api('POST', casePath(number, 'attachments'), { form: fd, timeout: UPLOAD_TIMEOUT_MS });
        if (r.ok && r.data && r.data.id !== undefined && r.data.id !== null) state.landed.push(String(r.data.id));
        else failed.push({ file: items[i].file, name: items[i].name, res: r.ok ? { ok: false, status: r.status, code: 'bad_response' } : r });
      }
      return failed;
    }

    /**
     * 送れなかった画像だけを送り直す（案件は増えない）。届いたか分からないものがあれば、先に案件を読んで、
     * 入っていたものは外す。**読めなければ送らない。**確かめずに送ると、同じ画像が 2 枚になる。
     */
    async function resendImages(number) {
      if (d.busy) return;
      lockControls(d, true);
      d.sending = true;
      let shown = false;
      try {
        let items = state.failed.filter(function (x) { return imageResendable(x.res, vocabNow); });
        const others = state.failed.filter(function (x) { return items.indexOf(x) < 0; });
        const unknown = items.filter(function (x) { return outcomeUnknown(x.res); });
        if (unknown.length > 0) {
          showMsg(formMsg, t.imagesChecking);
          const res = await api('GET', casePath(number));
          if (!res.ok || !res.data || !Array.isArray(res.data.attachments)) {
            showMsg(formMsg, [t.imagesCheckFailed, res.ok ? t.errors.bad_response : errorMessage(res, t)], 'error');
            return;
          }
          const landed = landedImages(unknown, res.data.attachments, state.landed);
          landed.forEach(function (x) { state.landed.push(x.id); });
          items = items.filter(function (x) { return !landed.some(function (y) { return y.item === x; }); });
        }
        state.failed = others.concat(await sendImages(number, items));
        shown = true;
      } finally {
        d.sending = false;
        lockControls(d, false);
      }
      if (shown) showDone(number);
    }

    function showDone(number) {
      const failed = state.failed;
      showMsg(formMsg, '');
      d.body.textContent = '';
      d.footer.textContent = '';
      d.body.appendChild(h('div', { class: 'issuepost-result' + (failed.length > 0 ? ' issuepost-msg-error' : ' issuepost-msg-ok'), role: failed.length > 0 ? 'alert' : 'status' },
        h('p', { class: 'issuepost-result-main', text: attachmentResultMessage(number, failed.length, t) })));
      let again = null;
      if (failed.length > 0) {
        d.body.appendChild(h('ul', { class: 'issuepost-failed-images' }, failed.map(function (x, i) {
          const img = h('img', { alt: fmt(t.imagesFailedAlt, { i: i + 1 }) });
          showThumb(img, x.file);
          return h('li', null,
            h('span', { class: 'issuepost-thumb' }, img),
            h('span', { class: 'issuepost-failed-image' },
              h('span', { text: x.name }),
              h('span', { class: 'issuepost-note', text: imageFailText(x.res, vocabNow, t) })));
        })));
        if (failed.some(function (x) { return imageResendable(x.res, vocabNow); })) {
          again = button(t.imagesResend, { primary: true, onclick: function () { guard(resendImages(number)); } });
          add(d.body, [again, h('p', { class: 'issuepost-note', text: t.imagesResendHint })]);
        }
      }
      const closeBtn = button(t.close, { primary: !again, onclick: function () { closeDialog(); } });
      add(d.footer, [button(t.openList, { onclick: function () { closeDialog(); guard(openListDialog()); } }), closeBtn]);
      (again || closeBtn).focus();
    }

    refreshControls();
    renderLimits();
    if (checking) guard(checkDrafts());
    else startWriting(null);

    /** 種別と区分の欄を語彙で埋める。前に選んでいた値を戻すので、書きかけの確かめが済んでから呼ぶ。 */
    function fillChoices(vocab) {
      kindSelect.textContent = '';
      // 種別を受け取った側が付けるアプリでは、報告する人に種別も区分も聞かない。欄は隠したまま、
      // 種別は台帳の決めた 1 つ、区分は呼ぶ側が画面から決めた値（無ければ一覧の先頭）を送る。
      const intake = intakeKind(vocab);
      kindField.hidden = intake !== '';
      intakeNote.hidden = intake === '';
      bodyInput.placeholder = intake ? t.intakeBodyHint : t.bodyHint;
      vocab.kinds.forEach(function (k) {
        if (intake && (!k || k.id !== intake)) return;
        if (k && typeof k.id === 'string') kindSelect.appendChild(h('option', { value: k.id, text: typeof k.label === 'string' && k.label !== '' ? k.label : k.id }));
      });
      const kindIds = Array.prototype.map.call(kindSelect.options, function (op) { return op.value; });
      const wanted = restorableChoice(saved && saved.kind, kindIds);
      if (wanted) kindSelect.value = wanted;
      // 前に選んだ種別が一覧から無くなっていたら、黙って先頭の種別で送らず、選び直してもらう
      else if (!intake && kindIds.length > 0 && choiceGone(saved && saved.kind, kindIds)) askAgain(kindSelect);
      const categories = vocabChoices(vocab.categories);
      categorySelect.textContent = '';
      categories.forEach(function (v) { categorySelect.appendChild(h('option', { value: v.id, text: v.label })); });
      const categoryIds = categories.map(function (v) { return v.id; });
      const wantedCategory = restorableChoice(!intake && saved && saved.category ? saved.category : o.category, categoryIds);
      if (wantedCategory) categorySelect.value = wantedCategory;
      else if (!intake && categories.length > 0 && choiceGone(saved && saved.category, categoryIds)) askAgain(categorySelect);
      categoryField.hidden = intake !== '' || categories.length === 0;
    }

    /** 選んでいない姿にする（空の選択肢を先頭に足して選ぶ）。 */
    function askAgain(select) {
      select.insertBefore(h('option', { value: '', text: t.choose }), select.firstChild);
      select.value = '';
    }

    // 語彙（種別・状態の言葉）と、同じ画面の案件と、見ている人を並べて読む。
    // 種別が読めなければ送れない（台帳は一覧に無い種別を拒否する）。書いた文は残したまま読み直せる。
    function loadKinds() {
      return loadVocab().then(function (vocab) {
        if (current !== d) return vocab;
        vocabNow = vocab;
        limits = limitsFrom(vocab);
        renderLimits();
        if (!checking) fillChoices(vocab);
        refreshControls();
        showMsg(formMsg, '');
        return vocab;
      }, function (err) {
        if (current !== d) return null;
        kindSelect.textContent = '';
        kindSelect.appendChild(h('option', { value: '', text: t.kindLoadFailed }));
        showMsg(formMsg, [kindField.hidden ? t.vocabLoadFailed : t.kindLoadFailed, errorMessage(err, t)], 'error');
        formMsg.appendChild(button(t.retry, {
          small: true,
          onclick: function () {
            showMsg(formMsg, t.loading);
            guard(loadKinds());
          },
        }));
        return null;
      });
    }
    const vocabReady = loadKinds();

    if (typeof o.screenId === 'string' && o.screenId !== '') {
      const sameReady = vocabReady.then(function (vocab) {
        return api('GET', '/v1/cases', { query: sameScreenQuery(o.screenId, o.environment, vocab) });
      });
      return Promise.all([sameReady, vocabReady, meReady.catch(function () { return null; })]).then(function (all) {
        if (current !== d || state.sent) return;
        const res = all[0];
        const vocab = all[1];
        const me = all[2];
        if (!res.ok || !res.data || !Array.isArray(res.data.cases)) {
          same.hidden = false;
          showMsg(sameMsg, t.sameLoadFailed, 'error');
          return;
        }
        const cases = res.data.cases.slice(0, SAME_SCREEN_MAX);
        if (cases.length === 0) return;
        cases.forEach(function (c) { sameList.appendChild(sameItem(c, vocab, me)); });
        same.hidden = false;
      });
    }
    return vocabReady.then(function () {});

    function sameItem(c, vocab, me) {
      const itemMsg = messageArea();
      const mine = me && isMine(c, me.person);
      const action = mine
        ? h('span', { class: 'issuepost-same-done', text: t.sameMine })
        : button(t.sameButton, { small: true });
      const li = h('li', { class: 'issuepost-same-item' },
        h('div', { class: 'issuepost-same-main' },
          h('span', { class: 'issuepost-number', text: c.number }),
          h('span', { class: 'issuepost-pill', text: labelFor(vocab && vocab.statuses, c.status) }),
          h('span', { class: 'issuepost-same-title', title: c.title, text: truncateTitle(c.title, 60) })),
        action,
        itemMsg);
      if (!mine) {
        action.addEventListener('click', function () {
          guard((async function () {
            if (d.busy || state.sent) return;
            action.disabled = true;
            const r = await api('POST', casePath(c.number, 'people'), { json: buildPeopleBody() });
            if (current !== d) return;
            if (!r.ok) {
              action.disabled = false;
              if (focusLost(d)) action.focus({ preventScroll: true });
              showMsg(itemMsg, [t.sameFailed, errorMessage(r, t)], 'error');
              return;
            }
            const done = h('span', { class: 'issuepost-same-done', text: r.data && r.data.added === false ? t.sameAlready : t.sameDone });
            li.replaceChild(done, action);
            showMsg(itemMsg, '');
          })());
        });
      }
      return li;
    }
  }

  // ---------------------------------------------------------------------------
  // 一覧と詳細
  // ---------------------------------------------------------------------------
  function openListDialog(options) {
    const wanted = caseNumberFrom(options);
    const d = createDialog(t.listTitle, 'list');
    if (!d) return Promise.resolve();
    const view = {
      cases: [], cursor: '', mine: false, assignee: '', showClosed: false,
      // 台帳に絞らせる条件と、問い合わせの世代（絞りを変えたあとに届いた前の応答を捨てる）
      filters: { environment: '', category: '', kind: '' }, generation: 0,
      // 一覧で選んだだけで、まだ決めていない種別（番号 → 種別）。描き直しても消えないように持つ
      picked: {},
      // 詳細の読み込みの世代。後から始めた読み込みがあれば、前の応答は捨てる（古い値に戻さない）
      detailGeneration: 0,
      readPending: false, // 同じ詳細を読み直しても、最初に表示できたときだけ既読にする
      // 人の名前（アプリの名前の口で引いたもの）。off は口が無いと分かったとき
      people: { names: {}, off: false },
      me: null, vocab: null, unread: new Set(), loaded: false, openNumber: '',
      askedAssignee: '', // 名前を引けず、確かめてもらっている担当（案件の番号と打った値）
      started: false, // 一覧を 1 回でも読みに行ったか
      gone: new Set(), // 未読にあるのに、開くと「無い」と答えられた番号（読める範囲が変わった案件）
    };

    const filterAll = h('button', { type: 'button', class: 'issuepost-seg', 'aria-pressed': 'true', text: t.filterAll });
    const filterMine = h('button', { type: 'button', class: 'issuepost-seg', 'aria-pressed': 'false', text: t.filterMine, disabled: true });
    const assigneeId = uid('assignee');
    const assigneeSel = h('select', { id: assigneeId, class: 'issuepost-input issuepost-filter-select' });
    // 表。まだのものを上に、終わったものは下の 1 行にたたむ（たたむ・開くは行を隠すだけ）。
    const rows = h('tbody', { role: 'rowgroup' });
    // 通知の欄は運営側だけ。だれかが分かるまで（loadMe が終わるまで）は隠しておく。
    const notifyTh = h('th', { scope: 'col', class: 'issuepost-col-notify', hidden: true, text: t.colNotify });
    function showsNotify() { return roleActions(view.me && view.me.roles).notify; }
    // 環境と区分の欄は、語彙にあるアプリだけ。
    const extras = [
      { key: 'environment', col: t.colEnvironment, list: function () { return vocabChoices(view.vocab && view.vocab.environments); }, value: function (c) { return c.place && c.place.environment; } },
      { key: 'category', col: t.colCategory, list: function () { return vocabChoices(view.vocab && view.vocab.categories); }, value: function (c) { return c.category; } },
    ];
    extras.forEach(function (x) { x.th = h('th', { scope: 'col', class: 'issuepost-col-' + x.key, hidden: true, text: x.col }); });
    // 種別の絞り込みは、受け取った側が種別を付けるアプリだけ（まだ付けていないものを探すため）。列は前からある。
    const kindFilter = { key: 'kind', col: t.colKind, list: function () { return intakeKind(view.vocab) ? vocabChoices(view.vocab.kinds) : []; } };
    const filterBoxes = extras.concat([kindFilter]);
    filterBoxes.forEach(function (x) {
      x.select = h('select', { id: uid(x.key + '-filter'), class: 'issuepost-input issuepost-filter-select' });
      x.box = h('label', { class: 'issuepost-filter', for: x.select.id, hidden: true }, h('span', { text: x.col + ':' }), x.select);
      x.select.addEventListener('change', function () {
        view.filters[x.key] = x.select.value;
        view.generation += 1;
        view.cases = [];
        view.cursor = '';
        view.loaded = false;
        renderRows();
        guard(loadPage(''));
      });
    });
    function shownExtras() { return extras.filter(function (x) { return x.list().length > 0; }); }
    function setupExtras() {
      filterBoxes.forEach(function (x) {
        const list = x.list();
        if (x.th) x.th.hidden = list.length === 0;
        x.box.hidden = list.length === 0;
        x.select.textContent = '';
        [{ id: '', label: t.filterAny }].concat(list).forEach(function (v) { x.select.appendChild(h('option', { value: v.id, text: v.label })); });
        x.select.value = view.filters[x.key]; // 作り直しても、選んでいたものと中身をずらさない
      });
    }
    function columnCount() { return String((showsNotify() ? 8 : 7) + shownExtras().length); }
    // 狭い画面では表の形を崩して並べる（component.css）。display を変えると表の意味が消えるので、role で残す
    const table = h('table', { class: 'issuepost-table', role: 'table' },
      h('thead', { role: 'rowgroup' }, h('tr', { role: 'row' },
        h('th', { scope: 'col', class: 'issuepost-col-number', text: t.colNumber }),
        extras.map(function (x) { return x.th; }),
        h('th', { scope: 'col', class: 'issuepost-col-kind', text: t.colKind }),
        h('th', { scope: 'col', class: 'issuepost-col-title', text: t.colTitle }),
        h('th', { scope: 'col', class: 'issuepost-col-reporter', text: t.colReporter }),
        h('th', { scope: 'col', class: 'issuepost-col-assignee', text: t.colAssignee }),
        h('th', { scope: 'col', class: 'issuepost-col-created', text: t.colCreatedDate }),
        h('th', { scope: 'col', class: 'issuepost-col-status', text: t.colStatus }),
        notifyTh)),
      rows);
    Array.prototype.forEach.call(table.querySelectorAll('th'), function (th) { th.setAttribute('role', 'columnheader'); });
    const outside = h('div', { class: 'issuepost-outside', hidden: true });
    const moreBtn = button(t.loadMore, { small: true });
    moreBtn.hidden = true;
    const listMsg = messageArea();
    const listView = h('div', { class: 'issuepost-listview' },
      h('div', { class: 'issuepost-list-filters' },
        h('div', { class: 'issuepost-segs', role: 'group', 'aria-label': t.filterLabel }, filterAll, filterMine),
        filterBoxes.map(function (x) { return x.box; }),
        h('label', { class: 'issuepost-filter', for: assigneeId }, h('span', { text: t.assigneeFilterLabel + ':' }), assigneeSel)),
      outside,
      h('div', { class: 'issuepost-table-wrap' }, table),
      h('div', { class: 'issuepost-more' }, moreBtn));
    const detailView = h('div', { class: 'issuepost-detailview', hidden: true });
    // 語彙か見ている人を読めなかったときの知らせ。一覧と詳細の両方で見えるように一番上へ置く
    const contextMsg = messageArea();
    add(d.body, [h('div', { class: 'issuepost-top-note' }, contextMsg), listView, detailView]);
    // 知らせは一覧と詳細で分ける。詳細を開いているあいだは詳細の分だけを出す
    const listNotice = h('div', null, listMsg);
    const detailMsg = messageArea();
    const detailNotice = h('div', { hidden: true }, detailMsg);
    add(d.notice, [listNotice, detailNotice]);
    /** 案件の詳細を、いまも開いているか。待つあいだに別の案件へ移っていたら、前の案件の知らせを出さない。 */
    function detailOpen(number) {
      return current === d && view.openNumber === number && !detailView.hidden;
    }
    function sayDetail(number, lines, kind) {
      if (detailOpen(number)) showMsg(detailMsg, lines, kind);
    }

    // 番号から開くと、一覧より先に詳細や保存結果が届くことがある。読み込み中の分にも反映する。
    let pendingRows = null;
    function findRow(number) {
      return view.cases.find(function (c) { return c.number === number; }) ||
        (pendingRows && pendingRows.get(number));
    }
    function updateRow(item) {
      let row = findRow(item.number);
      if (!row) {
        if (!pendingRows) return;
        row = { number: item.number };
        pendingRows.set(item.number, row);
      }
      if (Date.parse(row.updated_at) > Date.parse(item.updated_at)) return;
      // 一覧で使う値だけを移す。本文や返事は一覧に残さない。
      ['kind', 'category', 'status', 'approval_state', 'assignee_ref', 'notify', 'updated_at'].forEach(function (key) {
        if (hasOwn(item, key)) row[key] = item[key];
      });
    }

    /** 案件を書き換える。応答が来るまでは「送っている最中」とする（保存のあとの待ちは入れない）。 */
    async function patchCase(number, body) {
      d.sending = true;
      try {
        const res = await api('PATCH', casePath(number), { json: buildPatchBody(body) });
        // 保存後の読み直しが失敗しても、一覧には保存できた値を残す。
        if (res.ok && res.data && res.data.number === number) updateRow(res.data);
        return res;
      } finally {
        d.sending = false;
      }
    }
    d.unsaved = function () { return hasReplyDraft(replyDrafts.keys(), viewerKey(view.me)); };
    add(d.footer, button(t.close, { onclick: function () { closeDialog(); } }));

    function setFilter(mine) {
      view.mine = mine;
      filterAll.setAttribute('aria-pressed', mine ? 'false' : 'true');
      filterMine.setAttribute('aria-pressed', mine ? 'true' : 'false');
      renderRows();
    }
    filterAll.addEventListener('click', function () { setFilter(false); });
    filterMine.addEventListener('click', function () { setFilter(true); });
    assigneeSel.addEventListener('change', function () { view.assignee = assigneeSel.value; renderRows(); });
    moreBtn.addEventListener('click', function () { guard(loadPage(view.cursor)); });

    // 担当で絞る欄。選んでいたものは読み足しても残す。
    function renderAssigneeOptions() {
      const person = view.me && view.me.person;
      const opts = [{ value: '', label: t.assigneeFilterAll }];
      if (person) opts.push({ value: '@me', label: t.assigneeFilterMe });
      opts.push({ value: '@none', label: t.assigneeFilterNone });
      assigneeChoices(view.cases, person).forEach(function (ref) {
        opts.push({ value: 'r:' + ref, label: personLabel(ref, view.people.names, null, t, ref) });
      });
      const keep = opts.some(function (o) { return o.value === view.assignee; });
      if (!keep) view.assignee = '';
      assigneeSel.textContent = '';
      opts.forEach(function (o) { assigneeSel.appendChild(h('option', { value: o.value, text: o.label })); });
      assigneeSel.value = view.assignee;
    }

    /** 一覧を描き直す。行や「出ていない未読」の上にあったフォーカスは、描き直したあとの同じ所へ戻す。 */
    function renderRows() {
      const spot = focusSpot();
      drawRows();
      const back = spot && focusLost(d) ? listView.querySelector(spot) : null;
      if (back) back.focus({ preventScroll: true });
    }

    function focusSpot() {
      const a = document.activeElement;
      if (!a || !(rows.contains(a) || outside.contains(a))) return '';
      if (a.classList.contains('issuepost-fold-btn')) return '.issuepost-fold-btn';
      const at = a.closest('[data-number]');
      if (!at) return '';
      const number = '[data-number="' + cssEscape(at.getAttribute('data-number')) + '"]';
      if (at === a) return 'button' + number;
      return 'tr' + number + (a.tagName === 'SELECT' ? ' select' : ' .issuepost-btn');
    }

    /** 表に出ていない未読を、番号のボタンで並べる。最初の一覧を読み終えるまでは、どれが出ていないか分からないので出さない。 */
    function drawOutside(shown) {
      outside.textContent = '';
      const numbers = view.loaded ? unreadOutside(view.unread, shown).filter(function (n) { return !view.gone.has(n); }) : [];
      outside.hidden = numbers.length === 0;
      if (numbers.length === 0) return;
      const rest = numbers.length - UNREAD_OUTSIDE_MAX;
      add(outside, [
        h('span', { class: 'issuepost-unread', text: t.unreadOutside }),
        numbers.slice(0, UNREAD_OUTSIDE_MAX).map(function (n) {
          const b = button(n, { small: true, label: fmt(t.unreadOutsideOpen, { number: n }), onclick: function () { guard(openDetail(n)); } });
          b.setAttribute('data-number', n);
          return b;
        }),
        rest > 0 ? h('span', { class: 'issuepost-who', text: fmt(t.unreadOutsideMore, { n: rest }) }) : null,
      ]);
    }

    function drawRows() {
      rows.textContent = '';
      renderAssigneeOptions();
      const person = view.me && view.me.person;
      const shown = view.cases.filter(function (c) {
        // 一覧を読んだ後に種別・区分が変わり、絞り込みから外れた行は出さない。
        if (view.filters.kind && c.kind !== view.filters.kind) return false;
        if (view.filters.category && c.category !== view.filters.category) return false;
        return (!view.mine || isMine(c, person)) && passAssignee(c, view.assignee, person);
      });
      drawOutside(shown);
      if (view.loaded && shown.length === 0) {
        rows.appendChild(emptyRow(emptyListText(view.mine ? 'mine' : 'list', !!view.cursor, t)));
        moreBtn.hidden = !view.cursor;
        return;
      }
      const parts = splitByOpen(shown, view.vocab);
      if (view.loaded && parts.open.length === 0) rows.appendChild(emptyRow(emptyListText('open', !!view.cursor, t)));
      parts.open.forEach(function (c) { rows.appendChild(caseRow(c, true)); });
      if (parts.closed.length > 0) {
        const hiddenUnread = view.showClosed ? 0 : parts.closed.filter(function (c) { return view.unread.has(c.number); }).length;
        const toggle = h('button', {
          type: 'button',
          class: 'issuepost-fold-btn',
          'aria-expanded': view.showClosed ? 'true' : 'false',
          onclick: function () { view.showClosed = !view.showClosed; renderRows(); },
        },
        h('span', { class: 'issuepost-fold-mark', 'aria-hidden': 'true', text: view.showClosed ? '▾' : '▸' }),
        h('span', { text: closedFoldLabel(view.vocab, parts.closed.length, t) }),
        hiddenUnread > 0 ? h('span', { class: 'issuepost-unread', text: fmt(t.closedUnread, { n: hiddenUnread }) }) : null);
        rows.appendChild(h('tr', { class: 'issuepost-fold', role: 'row' }, h('td', { colspan: columnCount(), role: 'cell' }, toggle)));
        if (view.showClosed) parts.closed.forEach(function (c) { rows.appendChild(caseRow(c, false)); });
      }
      moreBtn.hidden = !view.cursor;
    }

    function emptyRow(text) {
      return h('tr', { class: 'issuepost-empty-row', role: 'row' }, h('td', { colspan: columnCount(), role: 'cell', class: 'issuepost-empty', text: text }));
    }

    function personCell(ref, person, empty) {
      return personLabel(ref, view.people.names, person, t, empty);
    }

    // 名前の口で、まだ引いていない人の名前を引く。引けたら一覧を描き直す（先に識別子で出しておく）。
    function fillListNames() {
      return loadNames(refsToName(view.cases, view.people.names), view.people).then(function (changed) {
        if (changed && current === d && !listView.hidden) renderRows();
      });
    }

    // 詳細を描く前に、その案件に出てくる人の名前を引く（描いたあとに描き直すと、書きかけの欄が消える）。
    function fillDetailNames(c) {
      return loadNames(refsToName([c], view.people.names), view.people).catch(function () { return false; });
    }

    function caseRow(c, isOpen) {
      const vocab = view.vocab;
      const person = view.me && view.me.person;
      const title = truncateTitle(c.title, 80);
      const titleCell = c.locked
        // 開けない案件（関わった案件だけを見せる設定で、関わっていない）。押せない行にする。
        ? h('td', { class: 'issuepost-col-title' },
          h('span', { class: 'issuepost-row-title', text: title }),
          h('span', { class: 'issuepost-row-meta', text: t.lockedNote }))
        : h('td', { class: 'issuepost-col-title' },
          h('button', {
            type: 'button',
            class: 'issuepost-title-btn',
            'data-number': c.number,
            onclick: function (e) { e.stopPropagation(); guard(openDetail(c.number)); },
          }, title));
      const ago = isOpen ? agoInfo(daysSince(c.created_at), t) : null;
      const tr = h('tr', {
        class: 'issuepost-case' + (c.locked ? ' issuepost-case-locked' : '') + (isMine(c, person) ? ' issuepost-case-mine' : ''),
        role: 'row',
        'data-number': c.number,
        onclick: c.locked ? null : function () { guard(openDetail(c.number)); },
      },
      h('td', { class: 'issuepost-col-number' }, h('span', { class: 'issuepost-number', text: c.number })),
      shownExtras().map(function (x) {
        return h('td', { class: 'issuepost-col-' + x.key + ' issuepost-who', text: labelFor(x.list(), x.value(c)) || t.none });
      }),
      h('td', { class: 'issuepost-col-kind' }, kindCell(c)),
      titleCell,
      h('td', { class: 'issuepost-col-reporter issuepost-who', text: personCell(c.reporter_ref, person, t.none) }),
      // 狭い画面では見出しが無いので、「まだ」だけでは何の欄か分からない。見出しの言葉を前に出す
      h('td', { class: 'issuepost-col-assignee issuepost-who', 'data-label': t.colAssignee, text: personCell(c.assignee_ref, person, t.assigneeNotYet) }),
      h('td', { class: 'issuepost-col-created issuepost-who' },
        h('span', { text: formatMonthDay(c.created_at) }),
        ago ? h('span', { class: 'issuepost-ago' + (ago.old ? ' issuepost-ago-old' : ''), text: ago.text }) : null),
      h('td', { class: 'issuepost-col-status' },
        h('span', { class: 'issuepost-pill issuepost-tone-' + statusTone(vocab, c.status), text: labelFor(vocab && vocab.statuses, c.status) }),
        view.unread.has(c.number) ? h('span', { class: 'issuepost-unread', text: t.unreadMark }) : null),
      showsNotify() ? h('td', { class: 'issuepost-col-notify issuepost-who' }, notifyMark(c, false) || t.none) : null);
      Array.prototype.forEach.call(tr.children, function (td) { td.setAttribute('role', 'cell'); });
      return tr;
    }

    /** 種別の札。まだ付けていないものは、点線で「未定」と分かる見た目にする。 */
    function kindBadge(c) {
      const vocab = view.vocab;
      const open = intakeKind(vocab) !== '' && c.kind === intakeKind(vocab);
      return h('span', { class: 'issuepost-kind' + (open ? ' issuepost-kind-open' : ''), text: labelFor(knownKinds(vocab), c.kind) });
    }

    /**
     * 一覧の種別の欄。受け取った側には、まだ付けていない行だけ選ぶ欄を出し、案件を開かずに付けられるようにする。
     * 選んだだけでは変えない（キーボードの矢印で選ぶ途中の値を送ると、承認できる人へ間違って知らせが届く）。
     */
    function kindCell(c) {
      const vocab = view.vocab;
      const intake = intakeKind(vocab);
      const can = roleActions(view.me && view.me.roles);
      if (c.locked || !intake || c.kind !== intake || !canChangeKind(vocab, can, c.kind)) return kindBadge(c);
      const kinds = vocabChoices(vocab.kinds);
      const picked = hasOwn(view.picked, c.number) ? view.picked[c.number] : c.kind;
      const sel = h('select', { class: 'issuepost-input issuepost-kind-select', 'aria-label': fmt(t.kindSelectFor, { number: c.number }) }, kinds.map(function (k) {
        return h('option', { value: k.id, text: k.label, selected: k.id === picked });
      }));
      const decide = button(t.kindDecide, { small: true, primary: true });
      decide.hidden = picked === c.kind;
      sel.addEventListener('change', function () {
        if (sel.value === c.kind) delete view.picked[c.number];
        else view.picked[c.number] = sel.value;
        decide.hidden = sel.value === c.kind;
      });
      decide.addEventListener('click', function () { guard(decideKind(c, sel.value)); });
      // 行を押すと案件が開くので、欄の中の操作は行へ伝えない
      return h('div', { class: 'issuepost-kind-pick', onclick: function (e) { e.stopPropagation(); } }, sel, decide);
    }

    async function decideKind(c, kind) {
      lockControls(d, true);
      const res = await patchCase(c.number, { kind: kind, expected: { kind: c.kind } });
      if (!res.ok && res.code === 'case_changed') {
        await showRowConflict(c.number);
        return;
      }
      lockControls(d, false);
      if (current !== d) return;
      if (!res.ok || !res.data || typeof res.data.number !== 'string') {
        showMsg(listMsg, [fmt(t.kindDecideFailed, { number: c.number }), res.ok ? t.errors.bad_response : errorMessage(res, t)], 'error');
        return;
      }
      delete view.picked[c.number];
      if (listView.hidden) {
        // 応答を待つあいだに詳細が開かれていたら、そこに出ている種別も新しくする
        if (view.openNumber === c.number) await reloadDetail(c.number, '');
        return;
      }
      renderRows();
      showMsg(listMsg, fmt(t.kindDecided, { number: c.number, kind: labelFor(knownKinds(view.vocab), res.data.kind) }), 'ok');
      const row = rows.querySelector('button[data-number="' + cssEscape(c.number) + '"]');
      if (row) row.focus();
    }

    /** 一覧で決めようとした行を、ほかの人が先に変えていた。その行を新しくしてから伝える。 */
    async function showRowConflict(number) {
      delete view.picked[number];
      let fresh = false;
      try {
        const res = await api('GET', casePath(number));
        fresh = res.ok && !!res.data && typeof res.data.number === 'string';
        if (fresh) updateRow(res.data);
      } finally {
        lockControls(d, false);
      }
      if (current !== d) return;
      showMsg(listMsg, [fmt(t.kindDecideFailed, { number: number }), fresh ? t.errors.case_changed : t.conflictStale], 'error');
      if (listView.hidden) return;
      renderRows();
      const row = rows.querySelector('button[data-number="' + cssEscape(number) + '"]');
      if (row) row.focus();
    }

    /** 知らせの結果。送れなかったものだけ赤にする。一度も送っていなければ null。 */
    function notifyMark(c, withTime) {
      const text = notifyStateText(c, t, withTime);
      if (!text) return null;
      return h('span', { class: c.notify.state === 'failed' ? 'issuepost-notify-bad' : null, text: text });
    }

    async function loadPage(cursor) {
      const generation = view.generation;
      const updates = new Map();
      pendingRows = updates;
      moreBtn.disabled = true;
      showMsg(listMsg, t.loading);
      const res = await api('GET', '/v1/cases', { query: listQuery(view.filters, cursor) });
      if (current !== d || generation !== view.generation) return;
      pendingRows = null;
      moreBtn.disabled = false;
      if (!res.ok || !res.data || !Array.isArray(res.data.cases)) {
        showMsg(listMsg, [t.listLoadFailed, res.ok ? t.errors.bad_response : errorMessage(res, t)], 'error');
        listMsg.appendChild(button(t.retry, { small: true, onclick: function () { guard(loadPage(cursor)); } }));
        return;
      }
      view.cases = view.cases.concat(res.data.cases.filter(function (c) { return c && typeof c.number === 'string'; }));
      updates.forEach(updateRow);
      view.cursor = typeof res.data.next_cursor === 'string' ? res.data.next_cursor : '';
      view.loaded = true;
      showMsg(listMsg, '');
      renderRows();
      guard(fillListNames());
    }

    function backToList() {
      detailView.hidden = true;
      detailView.textContent = '';
      showMsg(detailMsg, '');
      detailNotice.hidden = true;
      listNotice.hidden = false;
      listView.hidden = false;
      renderRows();
      const row = view.openNumber ? rows.querySelector('button[data-number="' + cssEscape(view.openNumber) + '"]') : null;
      (row || filterAll).focus();
    }

    async function openDetail(number) {
      view.openNumber = number;
      view.readPending = true;
      view.askedAssignee = '';
      const generation = view.detailGeneration += 1;
      delete view.picked[number];
      listView.hidden = true;
      listNotice.hidden = true;
      detailView.hidden = false;
      detailNotice.hidden = false;
      detailView.textContent = '';
      const backBtn = button(t.back, { small: true, onclick: backToList });
      add(detailView, backBtn);
      showMsg(detailMsg, t.loading);
      backBtn.focus();
      const res = await api('GET', casePath(number));
      const stale = function () { return !detailOpen(number) || generation !== view.detailGeneration; };
      if (stale()) return;
      if (!res.ok || !res.data || typeof res.data.number !== 'string') {
        if (res.status === 404) view.gone.add(number); // 押しても開けない番号を、一覧に並べ続けない
        showMsg(detailMsg, [t.detailLoadFailed, res.ok ? t.errors.bad_response : errorMessage(res, t)], 'error');
        return;
      }
      await fillDetailNames(res.data);
      if (stale()) return;
      renderDetail(res.data, '');
      if (replyDrafts.has(replyKey(number)) && roleActions(view.me && view.me.roles).answer) showMsg(detailMsg, t.replyRestored);
    }

    function markRead(number) {
      if (!view.readPending) return;
      view.readPending = false;
      // 見たことを残す。残せなくても詳細は見せる（未読の数が減らないだけ）。
      guard(api('POST', casePath(number, 'reads')).then(function (r) {
        if (!r.ok) return;
        view.unread.delete(number);
        if (current === d && !listView.hidden && !d.busy) renderRows();
      }));
    }

    /**
     * 詳細を読み直して描き直す。描けたらその案件、読めなければ null、ほかへ移っていて描かなかったら false。
     * keep なら、読めなかったときも今の表示（書きかけの返事）を消さない。応答を受けて決める関数でもよい。
     * okMessage は文か、読み直した案件を受けて { text, kind } を返す関数（描く前に呼ぶ）。
     */
    async function reloadDetail(number, okMessage, focusKey, keep) {
      const generation = view.detailGeneration += 1;
      const stale = function () { return !detailOpen(number) || generation !== view.detailGeneration; };
      const res = await api('GET', casePath(number));
      if (stale()) return false;
      const row = findRow(number);
      if (!res.ok || !res.data || res.data.number !== number ||
          (row && Date.parse(row.updated_at) > Date.parse(res.data.updated_at))) {
        if (!(typeof keep === 'function' ? keep(res) : keep)) renderDetail(null, '');
        return null;
      }
      await fillDetailNames(res.data);
      if (stale()) return false;
      renderDetail(res.data, typeof okMessage === 'function' ? okMessage(res.data) : okMessage, focusKey);
      return res.data;
    }

    /**
     * 開いている詳細を、読み直した語彙と見ている人で描き直す。before は、いま出ている詳細を読んだときに見ていた人。
     * 読めなくても、出ている内容は消さずに、もう一度読むボタンを出す。
     */
    async function refreshDetail(before) {
      const number = view.openNumber;
      let failed = null; // 前の表示を残したときの、読めなかった応答
      lockControls(d, true);
      try {
        await reloadDetail(number, '', '', function (res) {
          const shown = !!detailView.querySelector('.issuepost-detail-title');
          if (shown && detailKeepable(before, viewerKey(view.me), res)) failed = res;
          return !!failed;
        });
      } finally {
        lockControls(d, false);
      }
      if (!failed || !detailOpen(number)) return;
      showMsg(detailMsg, [t.detailStale, failed.ok ? t.errors.bad_response : errorMessage(failed, t)], 'error');
      const again = button(t.retry, { small: true, onclick: function () { guard(refreshDetail(before)); } });
      detailMsg.appendChild(again);
      if (focusLost(d)) again.focus();
    }

    /** 保存できたあとの読み直し。読めなくても、保存できたこと（saved）は必ず言う。言わないと送り直される。 */
    async function reloadSaved(number, saved, okMessage, focusKey) {
      if (await reloadDetail(number, okMessage, focusKey) === null) sayDetail(number, [saved, t.reloadFailed]);
    }

    function renderDetail(c, okMessage, focusKey) {
      detailView.textContent = '';
      showMsg(detailMsg, '');
      const backBtn = button(t.back, { small: true, onclick: backToList });
      if (!c) {
        add(detailView, backBtn);
        showMsg(detailMsg, t.detailLoadFailed, 'error');
        backBtn.focus();
        return;
      }
      updateRow(c);
      const vocab = view.vocab;
      const me = view.me;
      const heading = h('h3', { class: 'issuepost-detail-title', tabindex: '-1', text: c.title });
      const place = c.place && typeof c.place === 'object' ? c.place : {};
      // 知らせを送れなかったことがあれば、状態のすぐ下に 1 行（設計文書 受入条件 24）。
      // 運営側には「通知」の行に結果が出るので、同じことを 2 回は出さない。
      const seesNotify = showsNotify();
      const mark = seesNotify ? notifyMark(c, true) : null;
      const notifyFailed = mark ? '' : notifyFailedText(c, t);
      const statusCell = [
        labelFor(vocab && vocab.statuses, c.status),
        notifyFailed ? h('span', { class: 'issuepost-notify-failed', text: notifyFailed }) : null,
      ];
      const approvalRow = [t.colApproval, approvalCell(c)];
      const rowsDl = [
        [t.colNumber, c.number],
        [t.colKind, labelFor(knownKinds(vocab), c.kind)],
        [t.colStatus, statusCell],
        approvalRow,
        [t.colWaiting, waitingLabel(vocab, c.status, t)],
        [t.colAssignee, personLabel(c.assignee_ref, view.people.names, me && me.person, t, t.noAssignee)],
        [t.colScreen, [place.screen_id, place.feature_id].filter(Boolean).join(' / ') || t.none],
        [t.colCreated, formatDateTime(c.created_at) || t.none],
      ];
      shownExtras().forEach(function (x, i) { rowsDl.splice(1 + i, 0, [x.col, labelFor(x.list(), x.value(c)) || t.none]); });
      if (seesNotify) {
        rowsDl.splice(3 + shownExtras().length, 0, [t.colNotify, mark
          ? h('div', { class: 'issuepost-inline' }, mark, button(t.resend, { small: true, onclick: function () { guard(resend(c.number, { resend: true }, t.resent, t.resendFailed)); } }))
          : t.notifyNever]);
      }
      const reason = approvalReasonText(c);
      if (reason) rowsDl.splice(rowsDl.indexOf(approvalRow) + 1, 0, [t.colApprovalReason, h('div', { class: 'issuepost-text', text: reason })]);
      if (typeof c.people === 'number' && c.people > 0) rowsDl.push([t.colPeople, String(c.people)]);
      const dl = h('dl', { class: 'issuepost-dl' }, rowsDl.map(function (r) {
        return [h('dt', { text: r[0] }), h('dd', null, r[1])];
      }));

      const sections = [
        h('section', { class: 'issuepost-section' },
          h('h4', { class: 'issuepost-subtitle', text: t.bodyHeading }),
          h('div', { class: 'issuepost-text', text: typeof c.body === 'string' ? c.body : '' })),
      ];
      if (Array.isArray(c.replies)) {
        sections.push(h('section', { class: 'issuepost-section' },
          h('h4', { class: 'issuepost-subtitle', text: t.repliesHeading }),
          c.replies.length === 0
            ? h('p', { class: 'issuepost-note', text: t.repliesEmpty })
            : h('ul', { class: 'issuepost-replies' }, c.replies.map(function (r) {
              const who = personLabel(r && r.author_ref, view.people.names, me && me.person, t, '');
              const when = formatDateTime(r && (r.replied_at || r.created_at));
              return h('li', { class: 'issuepost-reply' },
                h('p', { class: 'issuepost-reply-meta', text: [who, when].filter(Boolean).join(t.metaSep) }),
                h('div', { class: 'issuepost-text', text: r && typeof r.body === 'string' ? r.body : '' }));
            }))));
      }
      if (Array.isArray(c.attachments)) {
        sections.push(h('section', { class: 'issuepost-section' },
          h('h4', { class: 'issuepost-subtitle', text: t.attachmentsHeading }),
          c.attachments.length === 0
            ? h('p', { class: 'issuepost-note', text: t.attachmentsEmpty })
            : h('ul', { class: 'issuepost-files' }, c.attachments.map(function (a) {
              const gone = a && (a.deleted === true || !!a.deleted_at);
              const size = a ? formatBytes(a.size_bytes) : '';
              const name = (a && typeof a.filename === 'string') ? a.filename : '';
              const label = name + (size ? '（' + size + '）' : '') + (gone ? t.attachmentDeleted : '');
              // 実体があるものだけ、中継の口を通して開ける（見てよい人にだけ台帳が欄を返す）。
              const path = !gone && a ? attachmentPath(c.number, a.id) : '';
              if (!path) return h('li', { text: label });
              const href = apiUrl(BASE, path);
              const isImage = DEFAULT_LIMITS.types.indexOf(a.mime) >= 0;
              return h('li', {},
                h('a', { class: 'issuepost-file-link', href: href, target: '_blank', rel: 'noopener noreferrer', 'aria-label': fmt(t.attachmentOpen, { name: name }) },
                  isImage ? h('img', { class: 'issuepost-file-thumb', src: href, alt: '', loading: 'lazy' }) : null,
                  h('span', { text: label })));
            }))));
      }

      add(detailView, [backBtn, heading, dl, sections]);
      const actions = actionSections(c);
      if (actions.length > 0) {
        add(detailView, h('section', { class: 'issuepost-section issuepost-actions' },
          h('h4', { class: 'issuepost-subtitle', text: t.actionsHeading }), actions));
      }
      if (okMessage) showMsg(detailMsg, okMessage.text || okMessage, okMessage.kind || 'ok');
      const target = focusKey ? detailView.querySelector('[data-focus-key="' + focusKey + '"]') : null;
      (target || heading).focus();
      markRead(c.number);
    }

    /** 承認の欄。運営側には、承認できる人へのお願いが届いたかと、頼み直すボタンを添える。 */
    function approvalCell(c) {
      const label = labelFor(view.vocab && view.vocab.approval_states, c.approval_state);
      const ask = askStateText(c, t);
      if (!ask) return label;
      const bad = c.approval_notify.state === 'failed' || c.approval_notify.state === 'not_attempted';
      return h('div', { class: 'issuepost-inline' },
        h('span', { text: label }),
        h('span', { class: bad ? 'issuepost-notify-bad' : null, text: ask }),
        button(t.askAgain, { small: true, onclick: function () { guard(resend(c.number, { resend_approval: true }, t.askedAgain, t.askFailed)); } }));
    }

    /** 知らせかお願いを送り直す。送るのは台帳の裏の流れなので、少し待ってから結果を読み直す。 */
    async function resend(number, what, okText, failText) {
      lockControls(d, true);
      try {
        const res = await patchCase(number, what);
        if (!res.ok) {
          sayDetail(number, [failText, errorMessage(res, t)], 'error');
          return;
        }
        await delay(SETTLE_MS);
        await reloadSaved(number, okText, okText);
      } finally {
        lockControls(d, false);
      }
    }

    function replyKey(number) {
      return JSON.stringify([viewerKey(view.me), number]);
    }

    /** 役割に応じた操作。operate = 種別・区分、状態と返事（1 つの「送る」）、approve = 承認、assign = 担当。 */
    function actionSections(c) {
      const can = roleActions(view.me && view.me.roles);
      const vocab = view.vocab;
      const person = view.me && typeof view.me.person === 'string' ? view.me.person : '';
      const out = [];

      /** 台帳へ送る。画面に出ている値を添えて、開いたあとにほかの人が変えていたら断らせる。 */
      function sendPatch(changes) {
        return patchCase(c.number, Object.assign({}, changes, { expected: expectedFor(c, changes) }));
      }

      /**
       * ほかの人が先に変えていた。いまの内容を読み直してから伝える。
       * 操作は、呼んだ側が止めたままにしておく（先に解くと、古い表示のままもう一度押せる）。
       * 書きかけの返事は replyDrafts が、承認の理由はここで戻す（承認の欄が無くなっていれば戻さない）。
       */
      async function showConflict(failed, fresh, focusKey) {
        const before = detailView.querySelector('[data-keep="approval-note"]');
        const note = before ? before.value : '';
        sayDetail(c.number, t.conflictReading);
        const reloaded = await reloadDetail(c.number, '', focusKey, true);
        if (!detailOpen(c.number)) return;
        const after = reloaded ? detailView.querySelector('[data-keep="approval-note"]') : null;
        if (after && note) after.value = note;
        showMsg(detailMsg, [failed, reloaded ? fresh : t.conflictStale], 'error');
      }

      /** 担当・承認・種別・区分を変える。**読み直して描き終えるまで操作を止めたままにする。** done は変わったときの文。 */
      async function patch(changes, focusKey, done) {
        lockControls(d, true);
        try {
          const res = await sendPatch(changes);
          if (!res.ok && res.code === 'case_changed') {
            await showConflict(t.actionFailed, t.errors.case_changed, focusKey);
            return;
          }
          if (!res.ok) {
            sayDetail(c.number, [t.actionFailed, errorMessage(res, t)], 'error');
            return;
          }
          await reloadSaved(c.number, done || t.changed, done || t.changed, focusKey);
        } finally {
          lockControls(d, false);
        }
      }

      /**
       * 打った識別子の人を担当にする。先に名前を引き、引けなければ 1 回だけ止めて確かめてもらう。同じ値で
       * もう一度押したら送る（名前を見せない相手も担当にできる）。名前を引くあいだも操作を止める。
       */
      async function assignTo(ref) {
        lockControls(d, true);
        try {
          const names = view.people.names;
          if (ref !== person && !view.people.off && !hasOwn(names, ref)) {
            sayDetail(c.number, t.assigneeChecking);
            await loadNames([ref], view.people).catch(function () { return false; });
            if (!detailOpen(c.number)) return;
          }
          const asked = JSON.stringify([c.number, ref]);
          if (assigneeNeedsCheck(ref, person, names) && view.askedAssignee !== asked) {
            view.askedAssignee = asked;
            sayDetail(c.number, fmt(t.assigneeUnknown, { ref: ref }), 'error');
            return;
          }
          view.askedAssignee = '';
          sayDetail(c.number, '');
          await patch({ assignee_ref: ref }, 'assignee', ref === person ? '' : fmt(t.assigneeDone, { name: personLabel(ref, names, null, t, ref) }));
        } finally {
          lockControls(d, false);
        }
      }

      /**
       * 状態と返事を送る。**読み直して描き終えるまで操作を止めたままにする。**先に解くと、欄に残った同じ文を
       * もう一度送れて、返事も知らせも 2 つになる。
       */
      async function answer(changes) {
        const withReply = hasOwn(changes, 'reply');
        // 読み直した案件から、送ったあとの文を決める。savedAt は状態だけを送ったときの保存の日時
        const saved = function (savedAt) {
          return function (latest) { return repliedMessage(latest, withReply ? lastReplyAt(latest, person) : savedAt || latest.updated_at, t); };
        };
        lockControls(d, true);
        try {
          sayDetail(c.number, t.sending);
          const res = await sendPatch(changes);
          if (!res.ok && res.code === 'case_changed') {
            await showConflict(withReply ? t.replyFailed : t.actionFailed, withReply ? t.conflictReply : t.errors.case_changed, 'status');
            return;
          }
          if (res.ok) {
            // 保存できた。待つあいだに画面を離れても、送った返事が書きかけとして戻らないよう、ここで捨てる
            replyDrafts.delete(replyKey(c.number));
            await delay(SETTLE_MS);
            await reloadSaved(c.number, t.repliedSaved, saved(res.data && res.data.updated_at), 'status');
            return;
          }
          if (!outcomeUnknown(res)) {
            // 書いた返事は欄に残したまま
            sayDetail(c.number, [withReply ? t.replyFailed : t.actionFailed, errorMessage(res, t)], 'error');
            return;
          }
          // 届いたか分からない。保存の途中かもしれないので少し待ち、読み直した案件に入っているかで決める
          sayDetail(c.number, t.replyChecking);
          await delay(SETTLE_MS);
          let landed = false;
          const latest = await reloadDetail(c.number, function (got) {
            landed = replyLanded(c, got, changes, person);
            if (!landed) return '';
            replyDrafts.delete(replyKey(c.number));
            return saved('')(got);
          }, '', true);
          if (landed) return;
          if (!latest) {
            sayDetail(c.number, t.replyUncheckable, 'error');
            return;
          }
          // 描き直すと状態の欄はいまの値に戻る。送り直したときに返事だけが入らないよう、選んでいた状態を戻す
          const unsent = unsentStatus(c, latest, changes);
          const statusSel = detailView.querySelector('[data-focus-key="status"]');
          if (unsent === 'keep' && statusSel) statusSel.value = changes.status;
          sayDetail(c.number, [t.replyUnknown,
            unsent === 'keep' && statusSel ? t.replyStatusKept : '',
            unsent === 'moved' ? t.replyStatusMoved : ''], 'error');
        } finally {
          lockControls(d, false);
        }
      }

      // 種別と区分。受け取った側が付けるアプリだけに出す（ほかのアプリは、報告した人が選んだまま）
      if (can.answer && intakeKind(vocab)) {
        const kinds = choicesWith(vocab.kinds, c.kind, labelFor(knownKinds(vocab), c.kind));
        const category = typeof c.category === 'string' ? c.category : '';
        const categories = vocabChoices(vocab.categories).length > 0 ? choicesWith(vocab.categories, category, category || t.none) : [];
        const mayKind = canChangeKind(vocab, can, c.kind);
        const kindSel = h('select', { id: uid('set-kind'), class: 'issuepost-input', 'data-focus-key': 'kind', disabled: !mayKind }, kinds.map(function (k) {
          return h('option', { value: k.id, text: k.label, selected: k.id === c.kind });
        }));
        const catSel = categories.length > 0
          ? h('select', { id: uid('set-category'), class: 'issuepost-input' }, categories.map(function (v) {
            return h('option', { value: v.id, text: v.label, selected: v.id === category });
          }))
          : null;
        const note = h('p', { class: 'issuepost-note', hidden: mayKind, text: mayKind ? t.kindAsksApproval : t.kindLockedNote });
        const apply = button(t.apply, { small: true, primary: true, disabled: true });
        const refresh = function () {
          apply.disabled = kindSel.value === c.kind && (!catSel || catSel.value === category);
          if (mayKind) note.hidden = kindNeedsApproval(vocab, c.kind) || !kindNeedsApproval(vocab, kindSel.value);
        };
        kindSel.addEventListener('change', refresh);
        if (catSel) catSel.addEventListener('change', refresh);
        apply.addEventListener('click', function () {
          const changes = {};
          if (kindSel.value !== c.kind) changes.kind = kindSel.value;
          if (catSel && catSel.value !== category) changes.category = catSel.value;
          guard(patch(changes, 'kind'));
        });
        out.push(h('div', { class: 'issuepost-action' }, field(t.kindLabel, kindSel), catSel ? field(t.categoryLabel, catSel) : null, note, apply));
      }

      if (can.answer) {
        const statuses = vocab && Array.isArray(vocab.statuses) ? vocab.statuses : [];
        const sel = h('select', { id: uid('status'), class: 'issuepost-input', 'data-focus-key': 'status' }, choicesWith(statuses, c.status).map(function (s) {
          return h('option', { value: s.id, text: s.label, selected: s.id === c.status });
        }));
        const draft = replyDrafts.get(replyKey(c.number)) || '';
        const text = h('textarea', { id: uid('reply'), class: 'issuepost-input issuepost-textarea', rows: '4', value: draft });
        text.addEventListener('input', function () {
          if (text.value.trim() === '') replyDrafts.delete(replyKey(c.number));
          else replyDrafts.set(replyKey(c.number), text.value);
        });
        const send = button(t.answerSend, { small: true, primary: true });
        send.addEventListener('click', function () {
          const changes = {};
          if (statuses.length > 0 && sel.value !== c.status) changes.status = sel.value;
          if (text.value.trim() !== '') changes.reply = text.value;
          if (!hasOwn(changes, 'status') && !hasOwn(changes, 'reply')) {
            showMsg(detailMsg, t.answerMissing, 'error');
            text.focus();
            return;
          }
          guard(answer(changes));
        });
        out.push(h('div', { class: 'issuepost-action' },
          statuses.length > 0 ? field(t.statusLabel, sel) : null, field(t.replyLabel, text), send));
      }

      if (can.approval && kindNeedsApproval(vocab, c.kind) && Array.isArray(vocab.approval_states) && vocab.approval_states.length > 0) {
        const sel = h('select', { id: uid('approval'), class: 'issuepost-input', 'data-focus-key': 'approval' }, choicesWith(vocab.approval_states, c.approval_state).map(function (s) {
          return h('option', { value: s.id, text: s.label, selected: s.id === c.approval_state });
        }));
        const note = h('input', { id: uid('note'), class: 'issuepost-input', type: 'text', maxlength: String(NOTE_MAX), autocomplete: 'off', 'data-keep': 'approval-note' });
        const apply = button(t.apply, { small: true, primary: true, disabled: true });
        sel.addEventListener('change', function () { apply.disabled = sel.value === c.approval_state; });
        apply.addEventListener('click', function () {
          const changes = { approval_state: sel.value };
          if (note.value.trim() !== '') changes.note = note.value.trim();
          guard(patch(changes, 'approval'));
        });
        out.push(h('div', { class: 'issuepost-action' }, field(t.approvalLabel, sel), field(t.approvalNote, note), apply));
      }

      if (can.assign) {
        // 候補は、読み込んだ案件に出てくる担当。台帳は名簿を持たないので、担当にできる人の一覧ではない
        const choices = h('datalist', { id: uid('assignees') }, assigneeChoices(view.cases, person).map(function (ref) {
          return h('option', { value: ref, text: personLabel(ref, view.people.names, null, t, ref) });
        }));
        const input = h('input', { id: uid('assignee'), class: 'issuepost-input', type: 'text', maxlength: String(REF_MAX), autocomplete: 'off', list: choices.id, value: c.assignee_ref || '', 'data-focus-key': 'assignee' });
        input.addEventListener('input', function () { view.askedAssignee = ''; });
        const setBtn = button(t.assigneeSet, { small: true, primary: true });
        setBtn.addEventListener('click', function () {
          const v = input.value.trim();
          if (!v) {
            showMsg(detailMsg, t.assigneeMissing, 'error');
            input.focus();
            return;
          }
          guard(assignTo(v));
        });
        const buttons = [setBtn];
        if (person && c.assignee_ref !== person) {
          buttons.push(button(t.assigneeMe, { small: true, onclick: function () { guard(patch({ assignee_ref: person }, 'assignee')); } }));
        }
        if (c.assignee_ref) {
          buttons.push(button(t.assigneeClear, { small: true, onclick: function () { guard(patch({ assignee_ref: null }, 'assignee')); } }));
        }
        out.push(h('div', { class: 'issuepost-action' }, field(t.assigneeLabel, input), choices, h('div', { class: 'issuepost-inline' }, buttons)));
      }

      return out;
    }

    /**
     * 語彙・見ている人・未読を読んで、窓に当てる。最初も「もう一度読む」もここを通る。
     * **読めているものは、読み直しの失敗で消さない**（出ていた操作の欄が消える）。読めなかったことは必ず知らせる
     * （黙っていると、権限が無いように見える）。未読だけの失敗は知らせない（入口の数は次の読み直しで直る）。
     */
    async function loadContext() {
      let problem = null;
      const orKeep = function (old) {
        return function (err) {
          if (!old) problem = problem || err;
          return old;
        };
      };
      const all = await Promise.all([
        view.vocab || loadVocab().catch(orKeep(null)),
        loadMe().catch(orKeep(view.me)),
        loadUnread().catch(function () { return null; }),
      ]);
      // 送っている途中に画面を描き直さない（止めた操作が、作り直されて動いてしまう）
      while (current === d && d.busy) await delay(200);
      if (current !== d) return;
      // 見ている人が前と違う（読めていなかった人が分かったときも）。前の人の一覧に、新しい人の操作を出さない
      const before = viewerKey(view.me);
      const other = viewerKey(all[1]) !== before;
      view.vocab = all[0];
      view.me = all[1];
      if (other) {
        view.generation += 1;
        view.cases = [];
        view.cursor = '';
        view.loaded = false;
        view.picked = {};
        view.people = { names: {}, off: false };
        view.unread = new Set();
        view.gone = new Set();
      }
      if (all[2] && Array.isArray(all[2].numbers)) view.unread = new Set(all[2].numbers);
      filterMine.disabled = !(view.me && view.me.person);
      notifyTh.hidden = !showsNotify();
      setupExtras();
      showMsg(contextMsg, problem ? [t.contextFailed, errorMessage(problem, t)] : '', problem ? 'error' : null);
      if (problem) {
        contextMsg.appendChild(button(t.retry, {
          small: true,
          onclick: function () {
            showMsg(contextMsg, t.loading);
            d.dialog.focus();
            guard(loadContext());
          },
        }));
      }
      const first = !view.started;
      view.started = true;
      const page = first || other ? loadPage('') : null;
      if (!page) renderRows();
      // 番号を渡されたら、その詳細から開く。語彙と見ている人を読んだあとでないと、操作の欄が出ない。一覧は裏で読む
      if (first && wanted) guard(openDetail(wanted));
      else if (detailOpen(view.openNumber)) {
        await refreshDetail(before);
      } else if (!first && focusLost(d)) {
        (problem ? contextMsg.querySelector('button') : filterAll).focus();
      }
      await page;
    }

    showMsg(listMsg, t.loading);
    return loadContext();
  }

  function cssEscape(value) {
    if (window.CSS && typeof window.CSS.escape === 'function') return window.CSS.escape(value);
    return String(value).replace(/["\\]/g, '\\$&');
  }

  // ---------------------------------------------------------------------------
  // 受け取りの設定
  // ---------------------------------------------------------------------------
  function openSettingsDialog(options) {
    const o = options && typeof options === 'object' ? options : {};
    // 中継で全員に届くアプリは、人に URL を貼らせる欄を出さない（登録が残っている人には、外せるように出す）
    const ownEndpoint = o.endpoint !== false;
    const relayNote = typeof o.note === 'string' && o.note !== '' ? o.note : t.relayNote;
    const d = createDialog(t.settingsTitle, 'settings');
    if (!d) return Promise.resolve();
    const content = h('div', { class: 'issuepost-settings' });
    const msg = messageArea();
    add(d.body, content);
    add(d.notice, msg);
    add(d.footer, button(t.close, { onclick: function () { closeDialog(); } }));

    async function load(focusKey) {
      showMsg(msg, t.loading);
      const res = await api('GET', '/v1/people/me/notify');
      if (current !== d) return;
      if (!res.ok || !res.data || typeof res.data !== 'object') {
        content.textContent = '';
        showMsg(msg, [t.settingsLoadFailed, res.ok ? t.errors.bad_response : errorMessage(res, t)], 'error');
        msg.appendChild(button(t.retry, { small: true, onclick: function () { guard(load('')); } }));
        return;
      }
      showMsg(msg, '');
      render(res.data, focusKey);
    }

    async function put(body) {
      lockControls(d, true);
      const res = await api('PUT', '/v1/people/me/notify', { json: body });
      lockControls(d, false);
      if (current !== d) return null;
      if (!res.ok || !res.data || typeof res.data !== 'object') {
        const lines = [t.saveFailed, res.ok ? t.errors.bad_response : errorMessage(res, t)];
        if (res.code === 'endpoint_not_allowed' && res.message) lines.push(res.message);
        showMsg(msg, lines, 'error');
        return null;
      }
      return res.data;
    }

    function render(s, focusKey) {
      content.textContent = '';
      const checkId = uid('enabled');
      const check = h('input', { id: checkId, type: 'checkbox', class: 'issuepost-check', checked: s.enabled !== false, 'data-focus-key': 'enabled' });
      check.addEventListener('change', function () {
        guard((async function () {
          const want = check.checked;
          const next = await put({ enabled: want });
          if (!next) {
            check.checked = !want;
            return;
          }
          render(next, 'enabled');
          showMsg(msg, t.saved, 'ok');
        })());
      });
      add(content, [
        h('div', { class: 'issuepost-check-row' }, check, h('label', { for: checkId, text: t.notifyEnabled })),
        h('p', { class: 'issuepost-note issuepost-text', text: relayNote }),
      ]);
      if (s.relay && typeof s.relay === 'object' && s.relay.last_result) {
        content.appendChild(h('p', { class: 'issuepost-note', text: fmt(ownEndpoint ? t.relayLast : t.lastNotice, { result: deliveryLabel(s.relay.last_result, t), at: formatDateTime(s.relay.at) || t.none }) }));
      }

      const ep = s.endpoint && typeof s.endpoint === 'object' ? s.endpoint : null;
      if (!ownEndpoint && !(ep && ep.tail)) {
        check.focus();
        return;
      }
      const sectionId = uid('endpoint');
      const section = h('section', { class: 'issuepost-section', 'aria-labelledby': sectionId },
        h('h3', { id: sectionId, class: 'issuepost-subtitle', text: t.endpointHeading }));
      if (ep && ep.tail) {
        section.appendChild(h('p', { class: 'issuepost-endpoint', text: fmt(t.endpointRegistered, { tail: ep.tail }) }));
        if (ep.last_status) {
          section.appendChild(h('p', { class: 'issuepost-note', text: fmt(t.endpointLast, { result: deliveryLabel(ep.last_status, t), at: formatDateTime(ep.last_tried_at) || t.none }) }));
        }
        const testBtn = button(t.endpointTest, { small: true });
        testBtn.setAttribute('data-focus-key', 'test');
        testBtn.addEventListener('click', function () { guard(sendTest()); });
        const removeBtn = button(t.endpointRemove, { small: true });
        removeBtn.setAttribute('data-focus-key', 'remove');
        const confirmRow = h('div', { class: 'issuepost-confirm', hidden: true },
          h('p', { text: t.endpointRemoveConfirm }),
          h('div', { class: 'issuepost-inline' },
            button(t.endpointRemove, { small: true, primary: true, onclick: function () { guard(removeEndpoint()); } }),
            button(t.cancel, { small: true, onclick: function () { confirmRow.hidden = true; removeBtn.focus(); } })));
        removeBtn.addEventListener('click', function () {
          confirmRow.hidden = false;
          confirmRow.querySelector('button').focus();
        });
        add(section, [h('div', { class: 'issuepost-inline' }, testBtn, removeBtn), confirmRow]);
      } else {
        section.appendChild(h('p', { class: 'issuepost-note', text: t.endpointNone }));
      }

      const urlInput = h('input', {
        id: uid('endpoint-url'), class: 'issuepost-input', type: 'url', inputmode: 'url',
        autocomplete: 'off', spellcheck: 'false', placeholder: 'https://', 'data-focus-key': 'url',
      });
      const saveBtn = button(t.endpointSave, { small: true, primary: true });
      saveBtn.addEventListener('click', function () {
        guard((async function () {
          const v = urlInput.value.trim();
          if (!v) {
            showMsg(msg, t.endpointMissing, 'error');
            urlInput.focus();
            return;
          }
          if (!looksLikeHttpsUrl(v)) {
            showMsg(msg, t.endpointNotHttps, 'error');
            urlInput.focus();
            return;
          }
          const next = await put({ endpoint_url: v });
          if (!next) return; // 欄はそのまま。直して送り直せる
          urlInput.value = '';
          render(next, 'url');
          showMsg(msg, t.endpointSaved, 'ok');
        })());
      });
      add(section, h('div', { class: 'issuepost-action' }, field(t.endpointInput, urlInput), saveBtn));
      content.appendChild(section);

      const target = focusKey ? content.querySelector('[data-focus-key="' + focusKey + '"]') : null;
      (target || check).focus();
    }

    async function sendTest() {
      showMsg(msg, t.endpointTesting);
      lockControls(d, true);
      const res = await api('POST', '/v1/people/me/notify/test');
      lockControls(d, false);
      if (current !== d) return;
      if (!res.ok || !res.data || typeof res.data.result !== 'string') {
        showMsg(msg, [t.testFailed, res.ok ? t.errors.bad_response : errorMessage(res, t)], 'error');
        return;
      }
      const text = notifyTestMessage(res.data.result, t);
      await load('test');
      showMsg(msg, text, res.data.result === 'ok' ? 'ok' : 'error');
    }

    async function removeEndpoint() {
      const next = await put({ clear_endpoint: true });
      if (!next) return;
      render(next, 'url');
      showMsg(msg, t.endpointRemoved, 'ok');
    }

    return load('');
  }

  // ---------------------------------------------------------------------------
  // 未読の数（窓を閉じたときと 60 秒ごとに読み直す）
  // ---------------------------------------------------------------------------
  const badges = [];
  let pollTimer = 0;
  let unreadInflight = null;

  function applyUnread(data) {
    const count = data ? data.unread : 0;
    const text = unreadBadgeText(count);
    badges.forEach(function (b) {
      b.num.textContent = text;
      b.sr.textContent = text ? fmt(t.badgeSr, { n: text }) : '';
      b.badge.hidden = text === '';
    });
  }

  function refreshBadges() {
    if (badges.length === 0) return Promise.resolve();
    if (unreadInflight) return unreadInflight;
    unreadInflight = loadUnread().then(applyUnread, function () {
      // 読めなかったときは前の表示のまま。次の読み直しで直る
    }).then(function () {
      unreadInflight = null;
    });
    return unreadInflight;
  }

  function onVisibility() {
    if (!document.hidden) refreshBadges();
  }

  function ensurePolling() {
    if (pollTimer) return;
    pollTimer = setInterval(function () {
      if (!document.hidden) refreshBadges();
    }, POLL_MS);
    document.addEventListener('visibilitychange', onVisibility);
  }

  function stopPollingIfIdle() {
    if (badges.length > 0 || !pollTimer) return;
    clearInterval(pollTimer);
    pollTimer = 0;
    document.removeEventListener('visibilitychange', onVisibility);
  }

  function mountBadge(el) {
    if (!el || typeof el.appendChild !== 'function') return null;
    const num = h('span', { class: 'issuepost-badge-num', 'aria-hidden': 'true' });
    const sr = h('span', { class: 'issuepost-sr' });
    const badge = h('span', { class: 'issuepost issuepost-badge', hidden: true }, num, sr);
    el.appendChild(badge);
    const entry = { badge: badge, num: num, sr: sr };
    badges.push(entry);
    ensurePolling();
    refreshBadges();
    return {
      refresh: function () { return refreshBadges(); },
      unmount: function () {
        const i = badges.indexOf(entry);
        if (i >= 0) badges.splice(i, 1);
        if (badge.parentNode) badge.parentNode.removeChild(badge);
        stopPollingIfIdle();
      },
    };
  }

  window.Issuepost = Object.freeze({
    open: function (opts) { guard(openReport(opts)); },
    openList: function (opts) { guard(openListDialog(opts)); },
    openSettings: function (opts) { guard(openSettingsDialog(opts)); },
    mountBadge: mountBadge,
  });
})();
