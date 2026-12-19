'use strict';
'require view';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

function logs() {
	return api.logs().catch(error => ({ error }));
}

return view.extend({
	load: logs,

	render: function(data) {
		const log = E('pre', { class: 'rbc-output', tabindex: 0, 'aria-label': _('Recent service logs') });
		const error = E('div', { role: 'alert' });
		const system = E('div');
		const technical = api.detailNode(_('Technical details'), '');
		const load = w.button(_('Load diagnostics'), 'cbi-button-neutral', async () => {
			const [ status, upgrade ] = await Promise.allSettled([ api.details(), api.upgrade() ]);
			const rows = [];
			if (upgrade.status === 'fulfilled') {
				rows.push(
					w.row(_('Package manager'), upgrade.value.package_manager),
					w.row(_('Architecture'), upgrade.value.architecture || '–'),
					w.row(_('sysupgrade keep.d'), upgrade.value.complete ? _('complete') : _('incomplete'))
				);
			}
			else
				rows.push(...api.errorNodes(upgrade.reason));
			if (status.status === 'fulfilled') {
				const info = status.value;
				technical.querySelector('pre').textContent = JSON.stringify(info, null, 2);
				rows.push(w.row(_('Installed version'), info.installed_version || _('Unknown')));
				if (info.discovery_error)
					rows.push(E('div', { class: 'alert-message warning' }, [ info.discovery_error ]));
				rows.push(technical);
			}
			else
				rows.push(...api.errorNodes(status.reason));
			system.replaceChildren(...rows);
			load.textContent = _('Refresh diagnostics');
		});

		function update(result) {
			if (result.error) {
				error.replaceChildren(E('div', { class: 'alert-message error' }, api.errorNodes(result.error)));
				return;
			}
			error.replaceChildren();
			const lines = result.lines || _('No logs');
			if (log.textContent !== lines) {
				log.textContent = lines;
				log.scrollTop = log.scrollHeight;
			}
		}

		update(data);
		return w.page(_('Logs and diagnostics'), [
			w.section(_('Recent service logs'), [
				error, log, w.button(_('Refresh logs'), 'cbi-button-action', () => logs().then(update))
			]),
			w.section(_('System information'), [ system, load ])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
