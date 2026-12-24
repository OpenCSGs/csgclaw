# User feedback

The workspace user menu offers **Submit feedback**. Settings → Feedback & help opens the same form and also provides the GitHub link. The feedback sign-in dialog explains the account requirement, offers the GitHub option, and returns to the form after authorization.

The form accepts text, up to six JPG/JPEG/PNG images of at most 20 MiB each, and up to three ZIP/RAR/7Z/TAR/GZ archives of at most 20 MiB each. Users can browse for files, paste screenshots, or drop a batch. The form gives a reason for each rejected file and explains where diagnostic archives are uploaded and how their links are used. `components/business/Feedback` owns the shared draft and dialog. `src/api/feedback.ts` sends images and archives as separate multipart fields.

`POST /api/v1/feedback` validates the multipart request, reads current login credentials, and supplies the running version, installed channel, username, and active OpenCSG site. The handler validates image and archive contents. `internal/feedback.Client` uploads images through the site's `/internal_api/upload?max_size=30m` endpoint and archives through `/internal_api/upload_with_ext?max_size=30m` so archive URLs can retain their extension. Both requests use the multipart field `file`. Local validation allows up to 180 MiB of attachments and caps the multipart request at 181 MiB. The portal receives one file per request, and its deployed gateway and storage proxy can impose their own limits. TAR, GZ, and standard unencrypted ZIP integrity checks read up to 256 MiB of expanded data per archive. Encrypted ZIP entries and other ZIP compression methods receive structural checks. RAR validation checks block headers and packed sizes without decoding file contents. RAR archives with encrypted headers cannot be verified. The client sends its Bearer token to the signed-in OpenCSG site's `POST /internal_api/feedbacks/report`. The portal's storage proxy uses the active access token in the `user_token` cookie for uploads. Redirects are rejected and error logs redact credentials and URL queries.

Portal verifies the caller through the configured Hub. The report carries `problem_module`, `problem_description`, `site_url`, `screenshot_urls` and `csgclaw` with `version`, `channel` and `archives` (name and URL pairs). Portal creates a LibreDesk ticket and adds the CSGClaw tag for Scion synchronization. The desktop never needs a support or Scion API key.

A successful submission displays the ticket reference, falling back to the numeric ticket ID. Saved issue receipts from older versions remain readable. The Web UI stores draft text, files, and the submission reference in browser IndexedDB, scoped to the current account and OpenCSG site. It restores the matching draft after reload and clears it after confirmed success or explicit discard. If browser storage is unavailable, the form warns before leaving with unsaved work.

The feedback form sends a random `request_id`. The server reserves it by account and site before contacting the upstream service and records the confirmed receipt in `feedback-submissions.json` in the application data directory. `POST /api/v1/feedback/status` reads that local record. A confirmed reference returns the existing receipt. A definite rejection releases the reservation so the same reference can be retried. If the upstream outcome is ambiguous, the reservation remains and is never forwarded again. The status remains unknown when the upstream service fails to deliver a receipt. Legacy multipart clients may omit `request_id` and continue to use the original submission contract.

Deploy Portal with desktop authentication and configure the LibreDesk CSGClaw tag and Scion rule before releasing the client. Rate limiting and confirmed configuration or authentication failures keep the draft editable for retry. Ticket delivery and subsequent Scion synchronization are separate operations.

## Screenshots

Browser captures of the actual Settings and FeedbackDialog components with a demo signed-in account. These previews show the UI and local image selection.

![Settings feedback actions](assets/settings-feedback.png)

![Feedback dialog with one selected image](assets/feedback-dialog.png)
