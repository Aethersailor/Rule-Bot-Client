'use strict';
'require view';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

async function backup(configOnly) {
	const data = await api.backup(configOnly);
	const binary = atob(data.archive);
	const bytes = new Uint8Array(binary.length);
	for (let i = 0; i < bytes.length; i++)
		bytes[i] = binary.charCodeAt(i);
	api.download(data.filename, bytes, 'application/gzip');
}

function restoreSection() {
	const file = E('input', {
		type: 'file', accept: '.gz,.tgz,.tar.gz', 'aria-label': _('Backup archive')
	});
	const restore = w.button(_('Restore backup'), 'cbi-button-negative', () => {
		const archive = file.files[0];
		w.confirmAction(_('Restore backup'),
			_('Restore %s? Both types replace settings and credentials. A full restore also replaces domains and delivery progress. The service will follow the restored settings.').format(archive.name),
			async () => {
				await api.restore(archive);
				file.value = '';
				restore.disabled = true;
				w.notice(_('Backup restored'));
			});
	});
	restore.disabled = true;
	file.addEventListener('change', () => {
		restore.disabled = !file.files.length || file.files[0].size > 4 * 1024 * 1024;
		if (file.files.length && restore.disabled)
			api.notifyError(new Error(_('Backup exceeds 4 MiB')));
	});
	return w.section(_('Restore backup'), [
		E('p', {}, [ _('Select a Rule-Bot Client .tar.gz archive up to 4 MiB.') ]),
		w.actions([ file, restore ])
	]);
}

return view.extend({
	load: function() { return api.upgrade().catch(error => ({ error })); },

	render: function(upgrade) {
		const sections = [];
		if (L.hasViewPermission()) {
			sections.push(
				w.section(_('Create backup'), [
					E('p', {}, [ _('Both archives include credentials, certificates and exclusions. Keep them private.') ]),
					w.row(_('Full backup'), w.button(_('Download full backup'), 'cbi-button-action', () => backup(false)),
						_('Includes collected domains and delivery progress. Both the archive and its unpacked files are limited to 4 MiB.')),
					w.row(_('Settings only'), w.button(_('Download settings'), 'cbi-button-neutral', () => backup(true)),
						_('Restoring settings alone keeps existing domains and delivery progress. Download large domain lists separately.')),
					w.link('results', _('Local results'))
				]),
				restoreSection()
			);
		}
		else {
			sections.push(E('p', { class: 'alert-message notice' }, [ _('Write access is required to download or restore a backup.') ]));
		}
		sections.push(w.section(_('Firmware upgrades'), [
			E('p', {}, [ _('After a firmware upgrade, reinstall the matching package or run /etc/rule-bot-client/recover.sh manually.') ]),
			upgrade.missing?.length ? E('div', { class: 'alert-message warning' }, [
				_('Missing from the firmware upgrade list'),
				E('pre', { class: 'rbc-output' }, [ upgrade.missing.join('\n') ])
			]) : null,
			upgrade.error ? E('div', { class: 'alert-message warning' }, api.errorNodes(upgrade.error)) :
				api.detailNode(_('sysupgrade keep.d') + ' · ' + (upgrade.complete ? _('complete') : _('incomplete')), upgrade.keep_list || '–')
		]));
		return w.page(_('Backup and restore'), sections);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
