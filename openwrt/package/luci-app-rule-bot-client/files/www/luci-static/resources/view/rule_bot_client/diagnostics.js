'use strict';
'require view';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

return view.extend({
	load: function() { return Promise.allSettled([ api.logs(), api.status(), api.upgrade() ]); },

	render: function(data) {
		const log = E('pre', { tabindex: 0, style: 'max-height: 45vh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere' });
		const runtime = E('div');
		const system = E('div');
		const details = api.detailNode(_('Technical details'), '');

		function update([ logs, status, upgrade ]) {
			log.textContent = logs.status === 'fulfilled' ? logs.value.lines || _('No logs') : logs.reason.detail || logs.reason.message;
			if (status.status === 'fulfilled') {
				details.querySelector('pre').textContent = JSON.stringify(status.value, null, 2);
				runtime.replaceChildren(details);
			}
			else {
				runtime.replaceChildren(...api.errorNodes(status.reason));
			}
			if (upgrade.status === 'fulfilled') {
				system.replaceChildren(
					w.row(_('Package manager'), upgrade.value.package_manager),
					w.row(_('Architecture'), upgrade.value.architecture || '–'),
					w.row(_('sysupgrade keep.d'), upgrade.value.complete ? _('complete') : _('incomplete'))
				);
			}
			else {
				system.replaceChildren(...api.errorNodes(upgrade.reason));
			}
		}

		update(data);
		return E('div', { class: 'cbi-map' }, [
			E('h2', {}, [ _('Logs and diagnostics') ]),
			w.section(_('Recent service logs'), [
				log, w.button(_('Refresh'), 'cbi-button-action', () => this.load().then(update))
			]),
			w.section(_('System information'), [ system, runtime ])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
