-- 区分（cases.category）と、環境・区分で一覧を絞るための索引（設計文書 §1・§3）。
--
-- 0002 の上に流す。足すだけなので、前の版のプログラムはこのまま動く
-- （category は既定値の空文字が入る）。

SET NAMES utf8mb4;

ALTER TABLE cases
  ADD COLUMN category VARCHAR(64) COLLATE utf8mb4_bin NOT NULL DEFAULT ''
    COMMENT 'アプリの中での区分。設定の一覧に対して検査する。区分を持たないアプリは空' AFTER kind,
  ADD KEY ix_cases_t_environment (source, tenant_ref, environment),
  ADD KEY ix_cases_t_category    (source, tenant_ref, category);
