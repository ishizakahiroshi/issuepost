-- issuepost — 部品と知らせのための追加
--
-- 対象: MariaDB 10.6 以降（0001_initial.sql と同じ）
-- 正本: docs/design.md の §1（担当・既読・受け取り設定）、§5（部品）、§8（知らせ）。
--       食い違ったら docs/design.md が正しい。
--
-- 0001 を書き換えずに足す。0001 は受け口 9 本の実装が既に使っているため。
--
-- この SQL が守っている決めごと（0001 と同じもの）:
--   * 台帳の外のテーブルへ外部キーを張らない。人を指す列は、アプリが持つただの文字列
--   * 人ごとの行を持っても、利用者の表にはしない。氏名・所属・権限は写さない
--   * 日時はすべて UTC

SET NAMES utf8mb4;

-- 担当。reporter_ref と同じく、アプリが持つただの識別子
ALTER TABLE cases
  ADD COLUMN assignee_ref VARCHAR(128) COLLATE utf8mb4_bin NULL
    COMMENT '担当。アプリ側の識別子' AFTER duplicate_of,
  ADD KEY ix_cases_t_assignee (source, tenant_ref, assignee_ref);

-- 担当の移り変わりも、状態・承認と同じ追記の表に残す。
-- 担当の識別子は 128 文字まで入る（assignee_ref と同じ）ので、from_value / to_value も広げる。
-- 0001 の VARCHAR(32) のままだと、長い識別子の担当を記録できない。
-- 担当を外したときの to_value は空文字（列が NOT NULL のため）。担当がいなかったときの from_value は NULL。
ALTER TABLE case_events
  MODIFY event_type ENUM('status','approval','assignee') NOT NULL,
  MODIFY from_value VARCHAR(128) COLLATE utf8mb4_bin NULL COMMENT '最初の 1 行は NULL',
  MODIFY to_value   VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '担当を外したときは空文字';

-- 「同じです」を押した人から案件を引く（部品の未読の数。人ごとに 60 秒おきに読み直す）。
-- 0001 の一意キーは (case_id, reporter_ref) の順なので、人からは引けない。
ALTER TABLE case_people
  ADD KEY ix_case_people_ref (reporter_ref);

-- 人ごとに、その案件を最後に見た日時。部品の「自分の要望の未読の数」に使う。
-- 自分の操作では未読にしないので、比べる相手は cases.updated_at ではなく、
-- case_events と case_replies のうち自分以外が起こした最新の行の日時。
CREATE TABLE case_reads (
  case_id     BIGINT UNSIGNED NOT NULL,
  viewer_ref  VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT '見た人。アプリ側の識別子',
  seen_at     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,

  PRIMARY KEY (case_id, viewer_ref),
  KEY ix_case_reads_viewer (viewer_ref),

  CONSTRAINT fk_case_reads_case FOREIGN KEY (case_id) REFERENCES cases (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  ROW_FORMAT=DYNAMIC
  COMMENT='人ごとに、案件を最後に見た日時';

-- 人ごとの受け取りの設定。行が無い人は「受け取る」。
-- 鍵は (tenant_ref, person_ref)。同じ識別子が顧客をまたいで別の人を指すことがあるため。
CREATE TABLE notify_prefs (
  tenant_ref  VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  person_ref  VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT 'アプリ側の識別子',
  enabled     TINYINT(1)   NOT NULL DEFAULT 1,
  updated_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,

  PRIMARY KEY (tenant_ref, person_ref)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  ROW_FORMAT=DYNAMIC
  COMMENT='人ごとの受け取りの設定';

-- 中継で届かない人が、自分で登録した受け取り先（チャットの受信 Webhook）。
-- 値は「知っている者が本人あてに何でも送れる」ので、合言葉と同じに扱う。
--   * 暗号にして保存する。暗号の鍵はデータベースに置かず、設定に置く
--     （データベースの控えだけが漏れても読めないようにするため）
--   * 画面とログには末尾だけを出す。末尾は暗号を解かずに出せるよう別の列に持つ
--   * 登録できるのは、設定に書いたホストと完全に一致する https の宛先だけ（受け口が検査する）
CREATE TABLE notify_endpoints (
  tenant_ref      VARCHAR(128) COLLATE utf8mb4_bin NOT NULL DEFAULT '',
  person_ref      VARCHAR(128) COLLATE utf8mb4_bin NOT NULL COMMENT 'アプリ側の識別子',
  url_ciphertext  VARBINARY(2048) NOT NULL COMMENT '暗号にした受け取り先',
  key_id          VARCHAR(32)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL
                  COMMENT 'どの鍵で暗号にしたか。鍵を入れ替えるときに使う',
  url_tail        VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL
                  COMMENT '画面とログに出す末尾',
  last_status     VARCHAR(20)  CHARACTER SET ascii COLLATE ascii_bin NULL
                  COMMENT '直近の結果（ok / http_error / bad_response / timeout / network / not_allowed）',
  last_tried_at   DATETIME     NULL,
  created_at      DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at      DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,

  PRIMARY KEY (tenant_ref, person_ref)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  ROW_FORMAT=DYNAMIC
  COMMENT='本人が登録した受け取り先。暗号にして保存する';

-- 知らせを送った結果。宛先 1 人につき 1 行。追記だけ。
-- 台帳に保存できたことと、相手に届いたことを分ける（case_replies.delivered_at と同じ考え）。
-- 送れなくても、状態の変更と返事の保存は失敗にしない（設計文書 §8）。
CREATE TABLE notify_deliveries (
  id            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  case_id       BIGINT UNSIGNED NOT NULL,
  trigger_type  ENUM('status','approval','assignee','reply','new_case') NOT NULL
                COMMENT '何が起きて送ったか',
  trigger_id    BIGINT UNSIGNED NULL COMMENT 'case_events か case_replies の行。new_case は空',
  person_ref    VARCHAR(128) COLLATE utf8mb4_bin NULL COMMENT '宛先の人。運営側の部屋あては空',
  route         ENUM('relay','endpoint','operator_room') NOT NULL
                COMMENT '中継・本人の登録・運営側の部屋のどれで送ったか',
  result        VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL
                COMMENT 'ok / skipped_disabled / no_route / http_error / bad_response / timeout / network / not_allowed',
  attempted_at  DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,

  PRIMARY KEY (id),
  KEY ix_notify_deliveries_case (case_id, attempted_at),
  KEY ix_notify_deliveries_failed (result, attempted_at),
  -- 受け取りの設定の画面に「中継で送った最新の結果」を出す
  KEY ix_notify_deliveries_person (person_ref, route, attempted_at),

  CONSTRAINT fk_notify_deliveries_case FOREIGN KEY (case_id) REFERENCES cases (id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
  ROW_FORMAT=DYNAMIC
  COMMENT='知らせを送った結果。追記だけ';
