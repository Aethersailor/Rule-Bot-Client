'use strict';
'require view';
'require form';
'require ui';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

async function editTarget(source, submit) {
	const trigger = document.activeElement;
	const manual = source.type === 'manual';
	const nikki = source.type === 'nikki';
	const map = new form.JSONMap({ target: { ...source } });
	const s = map.section(form.NamedSection, 'target', 'target');
	let o;
	if (manual) {
		o = s.option(form.Value, 'name', _('Display name'));
		o.rmempty = false;
		o = s.option(form.Value, 'url', _('Controller URL'),
			_('Use HTTP or HTTPS without a path. The controller may be offline when you save.'));
		o.rmempty = false;
		o.placeholder = 'http://192.168.1.2:9090';
		o.validate = (sid, value) => /^https?:\/\/[^/?#@\s]+\/?$/i.test(value) || _('Enter a controller address such as http://192.168.1.2:9090.');
	}
	if (nikki)
		w.flag(s.option(form.Flag, 'prefer_tls', _('Prefer the Nikki TLS controller')));

	o = s.option(form.Value, 'secret', manual ? _('Controller secret') : _('Controller secret override'),
		manual ? null : _('Leave the override unset to use the automatically discovered secret.'));
	o.password = true;
	o.placeholder = source.secret_set ? _('Secret configured; leave empty to preserve') : _('Optional');
	if (source.secret_set) {
		o = w.flag(s.option(form.Flag, 'clear_secret', manual ? _('Clear existing secret') : _('Clear secret override')));
		o.depends('secret', '');
	}

	if (nikki || manual) {
		o = s.option(form.Value, 'tls_server_name', _('TLS server name'));
		if (manual)
			o.depends('url', /^https:\/\//i);
		o = s.option(form.TextValue, 'ca_pem', _('Custom CA PEM'));
		o.rows = 4;
		o.placeholder = source.ca_set ? _('CA already configured; leave empty to preserve') : '-----BEGIN CERTIFICATE-----';
		if (manual)
			o.depends('url', /^https:\/\//i);
		if (source.ca_set) {
			o = w.flag(s.option(form.Flag, 'clear_ca', _('Clear existing CA')));
			o.depends('ca_pem', '');
			if (manual)
				o.depends('url', /^http:\/\//i);
		}
		o = w.flag(s.option(form.Flag, 'insecure_skip_verify', _('Skip certificate verification'),
			_('This disables server identity checks. Use a trusted CA whenever possible.')));
		if (manual)
			o.depends('url', /^https:\/\//i);
	}

	const error = E('div', { role: 'alert' });
	const apply = async () => {
		try {
			map.checkDepends();
			await map.parse();
			const fields = s.formvalue('target');
			const target = { ...source, secret: fields.secret, clear_secret: !fields.secret && fields.clear_secret === 'true' };
			if (manual) {
				target.name = fields.name.trim();
				target.url = fields.url.trim();
			}
			if (nikki)
				target.prefer_tls = fields.prefer_tls === 'true';
			if (nikki || manual) {
				const tls = nikki || /^https:/i.test(target.url);
				target.tls_server_name = tls ? fields.tls_server_name : '';
				target.insecure_skip_verify = tls && fields.insecure_skip_verify === 'true';
				target.ca_pem = tls ? fields.ca_pem.trim() : '';
				target.clear_ca = !target.ca_pem && fields.clear_ca === 'true';
				if (source.ca_set && !target.clear_ca && !tls)
					throw new Error(_('Clear the saved CA before switching to HTTP.'));
				if (target.insecure_skip_verify && (target.ca_pem || (source.ca_set && !target.clear_ca)))
					throw new Error(_('Choose either a custom CA or skipped verification.'));
			}
			ui.hideModal();
			submit(target);
		}
		catch (err) {
			error.replaceChildren(E('p', { class: 'alert-message error' }, [ err.message ]));
		}
	};

	const dialog = await map.render();
	ui.showModal(source.name ? _('Edit target') : _('Add target'), [
		dialog, error,
		E('div', { class: 'right rbc-actions' }, [
			w.button(_('Cancel'), 'cbi-button-neutral', () => {
				ui.hideModal();
				trigger.focus();
			}),
			w.button(_('Done'), 'cbi-button-positive', apply)
		])
	], 'rbc');
	dialog.querySelector('input:not([type="hidden"])')?.focus();
}

// Unset optional values are omitted by the backend. An untouched form can
// return an empty string or false for the same field.
function changed(source, saved) {
	return !saved || Object.keys(source).some(key => (source[key] || '') !== (saved[key] || ''));
}

return view.extend({
	load: function() { return api.details(); },

	render: function(status) {
		const writable = L.hasViewPermission();
		let settings = status.config;
		let sources = settings.sources.slice();
		const table = new ui.Table([ _('Enabled'), _('Listening target'), _('Controller URL'), _('Secret'), _('Action') ], {
			id: 'rule-bot-targets', captionClasses: { 4: 'cbi-section-actions' }, sortable: { 4: false }
		});
		const warning = E('div', { role: 'status' });
		const footer = E('div', { class: 'rbc-toolbar cbi-page-actions' }, [
			E('span', { role: 'status' }, [ _('Apply changes before testing edited targets.') ]),
			w.actions([
				w.button(_('Save and apply'), 'cbi-button-apply important', save),
				w.button(_('Reset'), 'cbi-button-reset', () => {
					sources = settings.sources.slice();
					refresh();
				})
			])
		]);
		const add = w.button(_('Add target'), 'cbi-button-add', () =>
			edit({ id: '', name: '', type: 'manual', enabled: true }, sources.length));
		const page = w.page(_('Listening targets'), [
			w.section(_('Mihomo controllers'), [
				E('div', { class: 'rbc-toolbar' }, [
					E('span', { class: 'rbc-hint' }, [ _('OpenClash and Nikki are detected locally. Add a target for each additional controller.') ]),
					writable ? add : null
				]),
				warning, table.render()
			]),
			writable ? footer : null
		]);

		function edit(source, index) {
			return editTarget(source, target => {
				sources[index] = target;
				refresh(index);
			});
		}

		function renderRow(source, index, pending) {
			const manual = source.type === 'manual';
			const adapter = status.adapters?.[source.id];
			const enabled = new ui.Checkbox(source.enabled ? '1' : '0', { disabled: !writable }).render();
			enabled.dataset.value = source.enabled ? '1' : '0';
			const input = enabled.querySelector('input');
			input.dataset.target = index;
			input.setAttribute('aria-label', _('Enable %s').format(source.name));
			input.addEventListener('change', () => {
				sources[index] = { ...source, enabled: input.checked };
				refresh(index);
			});

			let address = '–';
			if (manual)
				address = source.url;
			else if (source.enabled)
				address = adapter?.url || (adapter?.error ? api.detailNode(_('Unavailable'), adapter.error) : _('Automatic'));

			const hasSecret = source.secret || (source.secret_set && !source.clear_secret);
			const secret = manual
				? (hasSecret ? _('Configured') : _('Not configured'))
				: (hasSecret ? _('Override') : _('Automatic'));

			const test = w.button(_('Test connection'), 'cbi-button-action', () => w.probe(source));
			test.setAttribute('aria-label', _('Test connection to %s').format(source.name));
			test.disabled = !source.enabled || pending;
			const actions = w.actions([ test ]);
			if (writable) {
				actions.append(w.button(_('Edit'), 'cbi-button-edit', () => edit(source, index)));
				if (manual)
					actions.append(w.button(_('Delete'), 'cbi-button-neutral rbc-delete', () => {
						w.confirmAction(_('Delete target'), _('Delete %s? Collected domains and delivery progress will be kept.').format(source.name), () => {
							sources.splice(index, 1);
							refresh(index);
						});
					}));
			}
			const name = E('strong', {}, [ source.name ]);
			if (pending)
				name.appendChild(E('small', { class: 'rbc-meta' }, [ ' ', _('(unsaved)') ]));
			return [ enabled, name, E('div', {}, [ address ]), secret, actions ];
		}

		async function save() {
			if (settings.enabled && !sources.some(source => source.enabled))
				throw new Error(_('Enable at least one target or stop collection on the Overview page first.'));
			page.inert = true;
			try {
				const result = await api.save({ ...settings, sources });
				w.saved(result);
				try {
					status = await api.details();
				}
				catch (err) {
					status = { config: result.config, refresh_error: err.detail || err.message };
				}
				settings = status.config;
				sources = settings.sources.slice();
				showDiscovery();
				refresh();
			}
			finally {
				page.inert = false;
			}
		}

		function showDiscovery() {
			warning.replaceChildren();
			if (status.discovery_error || status.refresh_error)
				warning.appendChild(E('div', { class: 'alert-message warning' }, [
					status.refresh_error ? _('Settings saved. Could not refresh controller details.')
						: _('Unable to detect all controllers. Check the enabled targets and their addresses.'),
					api.detailNode(_('Technical details'), status.refresh_error || status.discovery_error)
				]));
		}

		function refresh(focus) {
			const saved = new Map(settings.sources.map(s => [ s.id, s ]));
			let dirty = sources.length !== saved.size;
			table.update(sources.map((s, i) => {
				const pending = changed(s, saved.get(s.id));
				dirty = dirty || pending;
				return renderRow(s, i, pending);
			}));
			footer.hidden = !dirty;
			if (focus != null)
				(table.render().querySelector('[data-target="' + focus + '"]') || add).focus();
		}

		showDiscovery();
		refresh();
		return page;
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
