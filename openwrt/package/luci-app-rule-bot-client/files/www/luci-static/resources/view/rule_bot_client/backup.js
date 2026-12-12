'use strict';
'require view';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

async function backup() {
	try {
		const data = await api.backup();
		const bytes = Uint8Array.from(atob(data.archive), c => c.charCodeAt(0));
		api.download(data.filename, bytes, 'application/gzip');
	}
	catch (err) {
		api.notifyError(err);
	}
}

return view.extend({
	load: function() { return api.upgrade().catch(error => ({ error })); },

	render: function(upgrade) {
		const file = E('input', {
			type: 'file', accept: '.gz,.tgz,.tar.gz', style: 'max-width: 100%', 'aria-label': _('Backup archive')
		});
		const restore = w.button(_('Restore backup'), 'cbi-button-negative', () => {
			const archive = file.files[0];
			w.confirmAction(_('Restore backup'),
				_('Restore %s? This replaces settings, credentials, collected domains and delivery progress. The service will follow the restored settings.').format(archive.name),
				async () => {
					await api.restore(archive);
					file.value = '';
					restore.disabled = true;
					w.notice(_('Backup restored'));
				});
		});
		restore.disabled = true;
		file.addEventListener('change', () => { restore.disabled = !file.files.length; });

		const sections = [ E('h2', {}, [ _('Backup and restore') ]) ];
		if (L.hasViewPermission()) {
			sections.push(
				w.section(_('Create backup'), [
					E('p', {}, [ _('The archive contains settings, saved credentials, certificates, exclusions, collected domains and delivery progress. Keep it private.') ]),
					w.button(_('Download backup'), 'cbi-button-action', backup)
				]),
				w.section(_('Restore backup'), [
					E('p', {}, [ _('Select a Rule-Bot Client .tar.gz archive up to 4 MiB.') ]),
					file, ' ', restore
				])
			);
		}
		else {
			sections.push(E('p', { class: 'alert-message notice' }, [ _('Write access is required to download or restore a backup.') ]));
		}
		sections.push(w.section(_('Firmware upgrades'), [
			E('p', {}, [ _('After a firmware upgrade, reinstall the matching package or run /etc/rule-bot-client/recover.sh manually.') ]),
			upgrade.error ? E('div', { class: 'alert-message warning' }, api.errorNodes(upgrade.error)) :
				api.detailNode(_('sysupgrade keep.d') + ' · ' + (upgrade.complete ? _('complete') : _('incomplete')), upgrade.keep_list || '–')
		]));
		return E('div', { class: 'cbi-map' }, sections);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
