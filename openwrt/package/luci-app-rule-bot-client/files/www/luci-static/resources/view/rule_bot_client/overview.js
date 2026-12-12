'use strict';
'require view';
'require poll';
'require ui';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

function link(page, title) {
	return E('a', { href: L.url('admin/services/rule_bot_client', page) }, [ title ]);
}

function summary(status, runtime) {
	const config = status.config;
	const storage = status.storage;
	const rows = [
		w.row(_('Work mode'), link('collection', config.work_mode === 'rulebot'
			? _('Local collection and Rule-Bot') : _('Local collection only')))
	];
	const output = [];
	if (runtime.output)
		output.push(_('%d domains').format(runtime.output.domains), ' · ');
	output.push(status.output.exists ? '%1024.2mB'.format(status.output.bytes) : _('No output file yet'));
	rows.push(w.row(_('Local results'), [ ...output, ' · ', link('results', _('View domains')) ],
		storage.available && !status.output.bytes ? _('Only domains handled by the final MATCH rule are collected.') : null));
	if (storage.available)
		rows.push(w.row(_('Storage'), [ storage.path, ' · ', _('%s free').format('%1024.2mB'.format(storage.free_bytes)) ]));
	else
		rows.push(w.row(_('Storage'), E('strong', {}, [ storage.error || _('Unavailable') ])));

	const bot = runtime.rule_bot;
	if (bot?.enabled) {
		const delivery = [ _('%d pending retries').format(bot.pending), ' · ',
			_('%s left to scan').format('%1024.2mB'.format(bot.unscanned_bytes)) ];
		if (bot.next_retry_at)
			delivery.push(' · ', _('Next retry at %s').format(w.date(bot.next_retry_at)));
		rows.push(w.row(_('Rule-Bot delivery'), delivery));
	}
	return rows;
}

function targetRow(source, status, runtime) {
	const instance = runtime.instances?.[source.id];
	const adapter = status.adapters?.[source.id];
	const error = instance?.recent_error || adapter?.error;
	let state = _('Waiting');
	if (status.service !== 'running')
		state = _('Stopped');
	else if (instance)
		state = instance.connected ? _('Connected') : _('Disconnected');
	else if (adapter?.error)
		state = _('Unavailable');

	const details = error ? w.button(_('Show error'), 'cbi-button-neutral', () => {
		ui.showModal(_('Recent error'), [
			E('p', {}, [ source.name ]),
			E('pre', { style: 'white-space: pre-wrap; overflow-wrap: anywhere' }, [ error ]),
			E('div', { class: 'right' }, E('button', { class: 'btn', click: ui.hideModal }, [ _('Close') ]))
		]);
	}) : '–';
	return [
		E('span', { style: 'overflow-wrap: anywhere' }, [ source.name ]), state,
		instance ? String(instance.captured_events) : '–', E('span', {
			'data-value': Date.parse(instance?.last_event_at) || 0
		}, [ w.date(instance?.last_event_at) ]), details
	];
}

return view.extend({
	load: function() { return api.status(); },

	render: function(status) {
		const writable = L.hasViewPermission();
		const toggle = new ui.Checkbox(status.config.enabled ? '1' : '0', { disabled: !writable }).render();
		const input = toggle.querySelector('input');
		const state = E('strong', { role: 'status' });
		const info = E('div');
		const warning = E('div', { role: 'alert' });
		const table = new ui.Table([ _('Listening target'), _('State'), _('Events'), _('Last event'), _('Recent error') ], {
			id: 'rule-bot-instances'
		});
		const restart = E('button', { class: 'btn cbi-button cbi-button-action', click: () =>
			run(() => api.service(status.service === 'running' ? 'restart' : 'start')) });
		const controls = [ state ];
		if (writable)
			controls.push(' ', restart);
		let busy = false;

		function update(fresh) {
			status = fresh;
			const running = status.service === 'running';
			// The last status file survives a service stop.
			const runtime = running ? status.runtime || {} : {};
			input.checked = status.config.enabled;
			restart.disabled = !input.checked;
			restart.textContent = running ? _('Restart') : _('Start');
			state.textContent = running ? _('Running') : _('Stopped');
			info.replaceChildren(...summary(status, runtime));
			const messages = [];
			if (status.discovery_error)
				messages.push(E('div', { class: 'alert-message warning' }, [
					_('Check the enabled controllers and their addresses.'), ' ', link('sources', _('Listening targets')),
					api.detailNode(_('Technical details'), status.discovery_error)
				]));
			if (input.checked && !running)
				messages.push(E('div', { class: 'alert-message warning' }, [
					_('The service is enabled but stopped.'), ' ', link('diagnostics', _('Logs and diagnostics'))
				]));
			if (warning.textContent !== messages.map(message => message.textContent).join(''))
				warning.replaceChildren(...messages);
			table.update(status.config.sources.filter(s => s.enabled).map(s => targetRow(s, status, runtime)),
				_('No enabled targets'));
		}

		async function run(action) {
			busy = input.disabled = restart.disabled = true;
			try {
				await action();
				update(await api.status());
			}
			catch (err) {
				input.checked = status.config.enabled;
				restart.disabled = !input.checked;
				api.notifyError(err);
			}
			finally {
				busy = input.disabled = false;
			}
		}

		input.addEventListener('change', () => run(() => api.save({ ...status.config, enabled: input.checked })));
		update(status);
		const stale = E('div', { role: 'status' });
		poll.add(async () => {
			if (busy)
				return;
			try {
				const fresh = await api.status();
				if (!busy) {
					stale.replaceChildren();
					update(fresh);
				}
			}
			catch (err) {
				stale.replaceChildren(E('p', { class: 'alert-message warning' }, [ _('Refresh failed. Showing the last known status.') ]));
			}
		}, 5);

		return E('div', { class: 'cbi-map' }, [
			E('h2', {}, [ _('Rule-Bot Client') ]), stale, warning,
			w.section(_('Overview'), [
				w.row(_('Enable service'), toggle, _('Starts or stops collection immediately and keeps this setting across reboots.')),
				w.row(_('Service status'), controls), info
			]),
			w.section(_('Listening targets'), [
				table.render(), E('p', {}, [ link('sources', _('Manage targets and test connections')) ])
			])
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
