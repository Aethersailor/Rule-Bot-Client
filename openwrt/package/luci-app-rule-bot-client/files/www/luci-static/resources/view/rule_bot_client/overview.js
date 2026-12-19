'use strict';
'require view';
'require poll';
'require ui';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

function text(node, value) {
	if (node.textContent !== value)
		node.textContent = value;
}

function visible(node, show) {
	const hidden = !show;
	if (node.hidden !== hidden)
		node.hidden = hidden;
}

function metric(title, value) {
	return E('div', {}, [ E('dt', {}, [ title ]), E('dd', {}, [ value ]) ]);
}

function targetRow(id) {
	const name = E('strong');
	const state = E('span', { class: 'rbc-state' });
	const events = E('span');
	const last = E('time');
	const test = w.button(_('Test connection'), 'cbi-button-action', () => w.probe({ id, name: name.textContent }));
	const error = api.detailNode(_('Recent error'), '');
	const detail = error.querySelector('pre');

	return {
		id,
		cells: [ name, E('div', {}, [ state, error ]), events, last, w.actions([ test ]) ],
		update(source, instance, running) {
			const connected = instance?.connected;
			const label = !running ? _('Stopped') : !instance ? _('Waiting')
				: connected ? _('Connected') : _('Disconnected');
			if (source.name !== name.textContent) {
				text(name, source.name);
				test.setAttribute('aria-label', _('Test connection to %s').format(source.name));
			}
			text(state, label);
			state.classList.toggle('rbc-ok', !!connected);
			state.classList.toggle('rbc-warn', running && !connected);
			text(detail, instance?.recent_error || '');
			visible(error, instance?.recent_error);
			text(events, instance ? String(instance.captured_events) : '–');
			const date = instance?.last_event_at || '';
			if (last.getAttribute('datetime') !== date) {
				last.dateTime = date;
				last.dataset.value = Date.parse(date) || 0;
				text(last, w.date(date));
			}
		}
	};
}

return view.extend({
	load: function() { return api.status(); },

	render: function(status) {
		const writable = L.hasViewPermission();
		const toggle = new ui.Checkbox(status.config.enabled ? '1' : '0', { disabled: !writable }).render();
		const input = toggle.querySelector('input');
		const restart = w.button('', 'cbi-button-action', () =>
			run(() => api.service(status.service === 'running' ? 'restart' : 'start')));
		const controls = w.actions([
			toggle, E('label', { for: input.id }, [ _('Enable service') ]), writable ? restart : null
		]);
		const version = E('small', { class: 'rbc-meta' });
		const state = E('span', { class: 'rbc-state', role: 'status' });
		const connected = w.link('sources', '');
		const mode = w.link('collection', '');
		const results = w.link('results', '');
		const path = E('span');
		const delivery = E('span');
		const deliveryRow = w.row(_('Rule-Bot delivery'), delivery);
		const empty = E('p', { class: 'rbc-hint' }, [ _('Only domains handled by the final MATCH rule are collected.') ]);
		const stale = E('div', { class: 'alert-message warning', role: 'status' }, [
			_('Refresh failed. Showing the last known status.')
		]);
		const issues = E('span');
		const warning = E('div', { class: 'alert-message warning', role: 'status' }, [
			issues, ' ', w.link('diagnostics', _('Logs and diagnostics'))
		]);
		const table = new ui.Table([ _('Listening target'), _('State'), _('Events'), _('Last event'), _('Action') ], {
			id: 'rule-bot-instances', captionClasses: { 4: 'cbi-section-actions' }, sortable: { 4: false }
		});
		let rows;
		let busy = false;
		let generation = 0;

		function update(fresh) {
			status = fresh;
			const running = status.service === 'running';
			// A stopped service leaves its last runtime file on disk.
			const runtime = running && status.runtime?.ready !== false ? status.runtime || {} : {};
			const { config, storage, output } = status;
			const sources = config.sources.filter(s => s.enabled);
			const offline = sources.filter(s => !runtime.instances?.[s.id]?.connected);
			if (input.checked !== config.enabled)
				input.checked = config.enabled;
			if (!busy && restart.disabled !== !config.enabled)
				restart.disabled = !config.enabled;
			text(version, status.installed_version || '');
			text(restart, running ? _('Restart') : _('Start'));
			const ready = running && !!runtime.instances;
			text(state, ready ? _('Running') : running ? _('Waiting') : _('Stopped'));
			state.classList.toggle('rbc-ok', ready);
			state.classList.toggle('rbc-warn', !ready && config.enabled);
			text(connected, _('%d of %d connected').format(sources.length - offline.length, sources.length));
			text(mode, config.work_mode === 'rulebot' ? _('Local collection and Rule-Bot') : _('Local collection only'));
			const size = output.exists ? '%1024.2mB'.format(output.bytes) : _('No output file yet');
			text(results, !storage.available ? _('Unavailable')
				: runtime.output ? (runtime.output.domains === 1 ? _('1 domain') : _('%d domains').format(runtime.output.domains)) + ' · ' + size : size);
			text(path, storage.available
				? storage.path + ' · ' + _('%s free').format('%1024.2mB'.format(storage.free_bytes))
				: storage.error || _('Unavailable'));
			visible(empty, storage.available && !output.bytes);
			const bot = runtime.rule_bot;
			visible(deliveryRow, bot?.enabled);
			if (bot?.enabled) {
				const summary = [ _('%d pending retries').format(bot.pending),
					_('%s left to scan').format('%1024.2mB'.format(bot.unscanned_bytes)) ];
				if (bot.next_retry_at)
					summary.push(_('Next retry at %s').format(w.date(bot.next_retry_at)));
				text(delivery, summary.join(' · '));
			}

			const alerts = [];
			if (config.enabled && !running)
				alerts.push(_('The service is enabled but stopped.'));
			if (running && offline.length)
				alerts.push(_('Waiting for a connection to %s.').format(offline.map(s => s.name).join(', ')));
			if (!storage.available)
				alerts.push(_('Storage is unavailable.'));
			text(issues, alerts.join(' '));
			visible(warning, alerts.length);

			// ui.Table.update() replaces every row. Keep its nodes for routine polls.
			const rebuild = !rows || rows.length !== sources.length || sources.some((s, i) => s.id !== rows[i].id);
			if (rebuild)
				rows = sources.map(s => targetRow(s.id));
			sources.forEach((s, i) => rows[i].update(s, runtime.instances?.[s.id], running));
			if (rebuild)
				table.update(rows.map(r => r.cells), _('No enabled targets'));
			visible(stale, false);
		}

		async function refresh() {
			const ticket = ++generation;
			try {
				const fresh = await api.status();
				if (ticket === generation)
					update(fresh);
			}
			catch (err) {
				if (ticket === generation)
					visible(stale, true);
			}
		}

		async function run(action) {
			busy = input.disabled = restart.disabled = true;
			++generation;
			try {
				const result = await action();
				if (result.config) {
					status.config = result.config;
					w.saved(result);
				}
				await refresh();
			}
			catch (err) {
				input.checked = status.config.enabled;
				api.notifyError(err);
			}
			finally {
				busy = input.disabled = false;
				restart.disabled = !input.checked;
			}
		}

		input.addEventListener('change', () => run(() => api.save({ ...status.config, enabled: input.checked })));
		update(status);
		poll.add(() => {
			if (!busy && !document.hidden)
				return refresh();
		}, 5);

		const page = w.page(_('Rule-Bot Client'), [
			stale,
			w.section(_('Overview'), [
				E('dl', { class: 'rbc-metrics' }, [
					metric(_('Service status'), state), metric(_('Listening targets'), connected),
					metric(_('Work mode'), mode), metric(_('Local results'), results)
				]),
				E('div', { class: 'rbc-toolbar' }, [
					controls, E('span', { class: 'rbc-hint' }, [ _('Starts or stops collection immediately and keeps this setting across reboots.') ])
				]),
				warning
			]),
			w.section(_('Listening targets'), [
				table.render(), w.link('sources', _('Manage listening targets'))
			]),
			w.section(_('Local results'), [
				w.row(_('Storage'), path), deliveryRow, empty, w.link('results', _('View domains'))
			])
		]);
		page.querySelector('h2').append(' ', version);
		return page;
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
