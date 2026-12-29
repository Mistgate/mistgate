//go:build !js

package store

import (
	"context"
	"fmt"
	"time"
)

// PauseRestored is the pause key of a rollout that was going when the backup was made.
const PauseRestored = "restored"

// HoldRestoredWork stops what a database out of a backup would go on with by itself: commands to nodes the owner gave before the
// backup was made. Nobody knows what became of them since, so each waits for the owner again. It runs on the restored files
// before a panel opens them, and a second run changes nothing.
//
//   - a running rollout of the agent or the OS is paused (PauseRestored). A pause that was there stays, with its reason;
//   - its steps on a node go back to the queue: a panel that followed them would send a command again or roll a node back by a
//     check of long ago. After Resume each node is looked at anew, and one that has the update is skipped;
//   - a cancelled rollout that waited for its last nodes ends: they get no more commands, and what they did is not known (no_answer);
//   - a schedule of a node update reads as missed: it does not start by itself;
//   - an SSH install is cancelled the way the owner's cancel does it, the panel ends it at start (RequeueNodeProvisionJobs): one
//     that only waited in the queue did not touch the server, of the others it is not known;
//   - a replacement of the panel's SSH key is held: which nodes have which key by now is not known;
//   - the number a router's next poll has to bring is forgotten: a poll of then must not pass as the next one;
//   - a proposal being applied ends as interrupted, and a plan of an agent that waited for a yes, or had it, expires.
func (s *Store) HoldRestoredWork(ctx context.Context, now time.Time) error {
	at := unix(now)
	// Older OS rows say that they are being cancelled in the params (update.isCancelWait).
	const cancelling = `(SELECT id FROM %s WHERE status = 'paused' AND (pause_key = 'cancel_wait' OR json_extract(pause_params_json, '$.cancel_requested') = 'true'))`
	const open = `(SELECT id FROM %s WHERE status IN ('running', 'paused'))`
	_, err := s.batch(ctx,
		Stmt{Query: `UPDATE update_step SET state = 'failed', error_key = 'no_answer', finished_at = ?
			WHERE state IN ('sent', 'gating') AND rollout_id IN ` + fmt.Sprintf(cancelling, "update_rollout"), Args: []any{at}},
		Stmt{Query: `UPDATE update_step SET state = 'pending', sent_at = 0, acked_at = 0, reconnected_at = 0, finished_at = 0, error_key = '',
			params_json = '{}', request_id = '', request_at = 0, answer_json = '', download_sha = '', answer_wait_seconds = 0,
			progress_phase = '', progress_rank = -1, progress_downloaded = 0, progress_total = 0, progress_speed = 0,
			progress_updated_unix = 0, progress_error = '', progress_source = ''
			WHERE state IN ('sent', 'gating') AND rollout_id IN ` + fmt.Sprintf(open, "update_rollout")},
		Stmt{Query: `UPDATE update_rollout SET status = 'paused', pause_key = '` + PauseRestored + `', pause_params_json = '{}' WHERE status = 'running'`},

		Stmt{Query: `UPDATE os_step SET state = 'failed', error_key = 'no_answer', finished_at = ?
			WHERE state IN ('sent', 'rebooting', 'gating') AND rollout_id IN ` + fmt.Sprintf(cancelling, "os_rollout"), Args: []any{at}},
		// A queued step loses its wait for a retry too: two hours from long ago would skip the node. What the run was to do and
		// that the owner has used the one retry of a failed step stay, and the boot a command found (OsRestoredBoot); a null in a
		// merge patch is no key.
		Stmt{Query: `UPDATE os_step SET state = 'pending', job_id = '', sends = 0, acked_at = 0, phase = '', phase_at = 0, boot_before = 0,
			kernel_from = '', kernel_to = '', pre_failed_json = '[]', sent_at = 0, reboot_at = 0, back_at = 0, finished_at = 0,
			error_key = '', params_json = json_patch('{}', json_object('mode', json_extract(params_json, '$.mode'),
				'retry_count', json_extract(params_json, '$.retry_count'), '` + OsRestoredBoot + `',
				json_extract(params_json, CASE state WHEN 'pending' THEN '$.` + OsRestoredBoot + `' ELSE '$.boot_hash' END)))
			WHERE state IN ('pending', 'sent', 'rebooting', 'gating') AND rollout_id IN ` + fmt.Sprintf(open, "os_rollout")},
		Stmt{Query: `UPDATE os_rollout SET status = 'paused', pause_key = '` + PauseRestored + `', pause_params_json = '{}' WHERE status = 'running'`},

		Stmt{Query: `UPDATE node_update_schedule SET missed_at = ? WHERE missed_at = 0`, Args: []any{at}},
		Stmt{Query: `UPDATE node_provision_job SET state = 'cancel_requested', phase = 'cancelling', updated_at = ?,
				error_code = CASE WHEN state = 'queued' AND attempt = 0 THEN 'cancelled_before_start' ELSE 'cancel_requested' END
			WHERE state IN ('queued', 'running')`, Args: []any{at}},
		Stmt{Query: `UPDATE proposal SET status = 'failed', outcome_code = 'interrupted', outcome_params = '{}', applied_at = ? WHERE status = 'applying'`,
			Args: []any{at}},
		Stmt{Query: `UPDATE panel_ssh_key_rotation SET held = 1 WHERE finished_at = 0`},
		Stmt{Query: `UPDATE router SET turn = '' WHERE turn <> ''`},
		Stmt{Query: `UPDATE mcp_plan SET status = 'expired' WHERE status IN ` + openStatuses},
	)
	return err
}
