'use strict';
'require view';
'require ui';
'require poll';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

const labels = {
	idle: _('Not checked'), checking: _('Checking'), available: _('Update available'),
	up_to_date: _('Up to date'), downloading: _('Downloading'), installing: _('Installing'),
	rolling_back: _('Rolling back'), rolled_back: _('Rolled back'), completed: _('Completed'),
	failed: _('Failed')
};

return view.extend({
	load: function() { return Promise.all([ api.config(), api.updateStatus() ]); },

	render: function([ settings, status ]) {
		const writable = L.hasViewPermission();
		const toggle = new ui.Checkbox(settings.auto_update ? '1' : '0', { disabled: !writable }).render();
		const input = toggle.querySelector('input');
		const info = E('div');
		const error = E('div', { role: 'alert' });
		const check = E('button', { class: 'btn cbi-button cbi-button-action', click: checkUpdate }, [ _('Check for updates') ]);
		const install = E('button', { class: 'btn cbi-button cbi-button-positive', click: () => {
			w.confirmAction(_('Install update'), _('The service may restart during installation. Configuration and collected data are preserved.'),
				async () => {
					await api.updateStart();
					showStatus({ state: 'checking' });
				}, 'cbi-button-positive');
		} }, [ _('Install update') ]);

		input.addEventListener('change', async () => {
			input.disabled = true;
			try {
				const saved = await api.updateConfig(input.checked);
				settings.auto_update = saved.enabled;
				w.notice(_('Settings applied'));
			}
			catch (err) {
				input.checked = settings.auto_update;
				api.notifyError(err);
			}
			finally {
				input.disabled = false;
			}
		});

		async function checkUpdate() {
			check.disabled = install.disabled = true;
			check.classList.add('spinning');
			try {
				await api.updateCheck();
			}
			catch (err) {
				api.notifyError(err);
			}
			check.classList.remove('spinning');
			await refresh();
		}

		async function refresh() {
			try {
				showStatus(await api.updateStatus());
			}
			catch (err) {
				error.replaceChildren(E('p', { class: 'alert-message warning' }, [ _('Refresh failed. Showing the last known status.') ]));
			}
		}

		function showStatus(current) {
			const state = current.state;
			const pkg = current.info;
			const busy = [ 'checking', 'downloading', 'installing', 'rolling_back' ].includes(state);
			if (busy)
				poll.add(refresh, 3);
			else
				poll.remove(refresh);

			check.disabled = busy;
			install.disabled = state !== 'available' || !pkg?.available;
			const rows = [ w.row(_('Update status'), E('strong', { class: busy ? 'spinning' : '', role: 'status' }, [ labels[state] || _('Unknown') ])) ];
			if (pkg) {
				const version = state === 'completed' ? pkg.latest_version : pkg.current_version;
				rows.push(
					w.row(_('Current version'), version),
					w.row(_('Latest version'), pkg.latest_version),
					w.row(_('Package manager'), pkg.package_manager),
					w.row(_('Architecture'), pkg.architecture),
					w.row(_('Package size'), '%1024.2mB'.format(pkg.size))
				);
				if (pkg.compatibility_warning)
					rows.push(E('div', { class: 'alert-message warning' }, [ pkg.compatibility_warning ]));
			}
			if (state !== 'idle' && current.updated_at)
				rows.push(w.row(_('Status updated'), w.date(current.updated_at)));
			if (current.error)
				rows.push(api.detailNode(_('Technical details'), current.error));
			info.replaceChildren(...rows);
			error.replaceChildren();
		}

		showStatus(status);
		const actions = writable ? [ check, ' ', install, ' ' ] : [];
		actions.push(w.button(_('Refresh'), 'cbi-button-neutral', refresh));
		return E('div', { class: 'cbi-map' }, [
			E('h2', {}, [ _('Software update') ]),
			w.section(_('Update settings'), [
				w.row(_('Automatic updates'), toggle,
					_('Check GitHub Releases daily at 04:17 router time and install the latest stable release. This setting takes effect immediately.'))
			]),
			w.section(_('Version information'), [ info, error ]),
			E('div', { class: 'cbi-page-actions' }, actions)
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
