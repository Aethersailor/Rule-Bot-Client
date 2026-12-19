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

function active(state) {
	return [ 'checking', 'downloading', 'installing', 'rolling_back' ].includes(state);
}

return view.extend({
	load: function() { return Promise.all([ api.status(), api.updateStatus() ]); },

	render: function([ device, status ]) {
		const writable = L.hasViewPermission();
		const toggle = new ui.Checkbox(device.config.auto_update ? '1' : '0', { disabled: !writable }).render();
		const input = toggle.querySelector('input');
		const installed = E('strong');
		const state = E('strong', { role: 'status' });
		const info = E('div');
		const error = E('div', { class: 'alert-message warning', role: 'status' }, [
			_('Refresh failed. Showing the last known status.')
		]);
		let loading = false;
		const check = w.button(_('Check for updates'), 'cbi-button-action', async () => {
			setLoading(true);
			try {
				await api.updateCheck();
			}
			finally {
				await readStatus();
			}
		});
		const install = w.button(_('Install update'), 'cbi-button-positive', () => {
			w.confirmAction(_('Install update'), _('The service may restart during installation. Configuration and collected data are preserved.'),
				async () => {
					await api.updateStart();
					showStatus({ state: 'checking' });
				}, 'cbi-button-positive');
		});
		const reload = w.button(_('Refresh'), 'cbi-button-neutral', readStatus);

		input.addEventListener('change', async () => {
			setLoading(true);
			try {
				const saved = await api.updateConfig(input.checked);
				device.config.auto_update = saved.enabled;
				w.notice(_('Settings applied'));
			}
			catch (err) {
				input.checked = device.config.auto_update;
				api.notifyError(err);
			}
			finally {
				setLoading(false);
			}
		});

		function setLoading(value) {
			loading = value;
			reload.disabled = loading;
			check.disabled = loading || active(status.state);
			input.disabled = check.disabled || !writable;
			install.disabled = loading || !error.hidden || status.state !== 'available'
				|| !status.info?.available || status.info.current_version !== device.installed_version;
		}

		async function readStatus() {
			setLoading(true);
			try {
				const current = await api.updateStatus();
				if (!active(current.state))
					device = await api.status();
				showStatus(current);
			}
			catch (err) {
				error.hidden = false;
			}
			finally {
				setLoading(false);
			}
		}

		function refresh() {
			if (!loading && !document.hidden)
				return readStatus();
		}

		function showStatus(current) {
			error.hidden = true;
			const busy = active(current.state);
			if (busy)
				poll.add(refresh, 3);
			else
				poll.remove(refresh);
			if (busy && current.state === status.state && current.updated_at === status.updated_at && state.textContent)
				return;

			status = current;
			const pkg = current.info;
			installed.textContent = device.installed_version || _('Unknown');
			input.checked = device.config.auto_update;
			state.textContent = labels[current.state] || _('Unknown');
			state.classList.toggle('spinning', busy);
			const rows = [];
			if (pkg) {
				rows.push(
					w.row(_('Latest version'), pkg.latest_version),
					w.row(_('Package manager'), pkg.package_manager),
					w.row(_('Architecture'), pkg.architecture),
					w.row(_('Package size'), '%1024.2mB'.format(pkg.size))
				);
				if (pkg.current_version !== device.installed_version)
					rows.push(w.row(_('Version at last check'), pkg.current_version));
				if (pkg.compatibility_warning)
					rows.push(E('div', { class: 'alert-message warning' }, [ pkg.compatibility_warning ]));
			}
			if (current.state !== 'idle' && current.updated_at)
				rows.push(w.row(_('Status updated'), w.date(current.updated_at)));
			if (current.error)
				rows.push(api.detailNode(_('Technical details'), current.error));
			info.replaceChildren(...rows);
			setLoading(false);
		}

		showStatus(status);
		return w.page(_('Software update'), [
			w.section(_('Version information'), [
				w.row(_('Installed version'), installed), w.row(_('Update status'), state), info, error,
				w.actions(writable ? [ check, install, reload ] : [ reload ])
			]),
			w.section(_('Update settings'), [
				w.row(_('Automatic updates'), toggle,
					_('Check GitHub Releases daily at 04:17 router time and install the latest stable release. This setting takes effect immediately.'))
			])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
