-- 種別・区分の付け直しの経緯と、承認のお願いの知らせ（設計文書 §1・§8）。
--
-- 0003 の上に流す。どちらも一覧の末尾へ足すだけなので、前の版のプログラムはこのまま動く。
-- **新しいプログラムより先に流す。**後にすると、種別の付け直しを経緯に残せない。
--
-- approval_follow は、種別に連れて動いた承認。人が選んだ承認（approval）と分けて残す。

SET NAMES utf8mb4;

ALTER TABLE case_events
  MODIFY event_type ENUM('status','approval','assignee','kind','category','approval_follow') NOT NULL;

ALTER TABLE notify_deliveries
  MODIFY trigger_type ENUM('status','approval','assignee','reply','new_case','approval_request') NOT NULL
         COMMENT '何が起きて送ったか';
