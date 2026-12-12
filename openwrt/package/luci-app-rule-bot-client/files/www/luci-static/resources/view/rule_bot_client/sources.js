'use strict';
'require view';
'require form';
'require ui';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

async function probe(source) {
	const close = E('div', { class: 'right' }, E('button', { class: 'btn', click: ui.hideModal }, [ _('Close') ]));
	ui.showModal(_('Test connection'), [ E('p', { class: 'spinning' }, [ source.name ]) ]);
	try {
		const result = await api.probe(source.id);
		ui.showModal(_('Connected'), [
			w.row(_('Controller URL'), result.url),
			w.row(_('Mihomo version'), result.version?.version || '–'),
			w.row(_('Test duration'), result.latency_ms + ' ms'),
			api.detailNode(_('Technical details'), JSON.stringify(result, null, 2)), close
		]);
	}
	catch (err) {
		ui.showModal(_('Test connection'), [ ...api.errorNodes(err), close ]);
	}
}

async function editTarget(source, submit) {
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
		w.flag(s, 'prefer_tls', _('Prefer the Nikki TLS controller'));

	o = s.option(form.Value, 'secret', manual ? _('Controller secret') : _('Controller secret override'),
		manual ? null : _('Leave the override unset to use the automatically discovered secret.'));
	o.password = true;
	o.placeholder = source.secret_set ? _('Secret configured; leave empty to preserve') : _('Optional');
	if (source.secret_set) {
		o = w.flag(s, 'clear_secret', manual ? _('Clear existing secret') : _('Clear secret override'));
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
			o = w.flag(s, 'clear_ca', _('Clear existing CA'));
			o.depends('ca_pem', '');
			if (manual)
				o.depends('url', /^http:\/\//i);
		}
		o = w.flag(s, 'insecure_skip_verify', _('Skip certificate verification'),
			_('This disables server identity checks. Use a trusted CA whenever possible.'));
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
			submit(target);
			ui.hideModal();
		}
		catch (err) {
			error.replaceChildren(E('p', { class: 'alert-message error' }, [ err.message ]));
		}
	};

	ui.showModal(source.name ? _('Edit target') : _('Add target'), [
		await map.render(), error,
		E('div', { class: 'right' }, [
			E('button', { class: 'btn', click: ui.hideModal }, [ _('Cancel') ]), ' ',
			w.button(_('Done'), 'cbi-button-positive', apply)
		])
	]);
}

return view.extend({
	load: function() { return api.status(); },

	render: function(status) {
		const writable = L.hasViewPermission();
		const settings = status.config;
		const sources = settings.sources.slice();
		const table = new ui.Table([ _('Enabled'), _('Listening target'), _('Controller URL'), _('Secret'), _('Action') ], {
			id: 'rule-bot-targets', captionClasses: { 4: 'cbi-section-actions' }, sortable: { 4: false }
		});
		const footer = E('div');
		const page = E('div', { class: 'cbi-map' }, [
			E('h2', {}, [ _('Listening targets') ]),
			w.section(_('Mihomo controllers'), [
				E('div', { class: 'cbi-section-descr' }, [ _('OpenClash and Nikki are detected locally. Add a target for each additional controller.') ]),
				table.render()
			])
		]);

		const edit = (source, index) => editTarget(source, target => {
			sources[index] = target;
			refresh();
		}).catch(api.notifyError);

		function renderRow(source, index) {
			const manual = source.type === 'manual';
			const adapter = status.adapters?.[source.id];
			const pending = !settings.sources.includes(source);
			const enabled = new ui.Checkbox(source.enabled ? '1' : '0', { disabled: !writable }).render();
			enabled.dataset.value = source.enabled ? '1' : '0';
			const input = enabled.querySelector('input');
			input.dataset.target = index;
			input.setAttribute('aria-label', _('Enable %s').format(source.name));
			input.addEventListener('change', () => {
				sources[index] = { ...source, enabled: input.checked };
				refresh();
				table.render().querySelector('[data-target="' + index + '"]').focus();
			});

			let address = '–';
			if (manual)
				address = source.url;
			else if (source.enabled)
				address = adapter?.url || (adapter?.error ? api.detailNode(_('Unavailable'), adapter.error) : _('Waiting'));

			const hasSecret = source.secret || (source.secret_set && !source.clear_secret);
			const secret = manual
				? (hasSecret ? _('Configured') : _('Not configured'))
				: (hasSecret ? _('Override') : _('Automatic'));

			const test = w.button(_('Test connection'), 'cbi-button-action', () => probe(source));
			test.disabled = !source.enabled || pending;
			const actions = E('div', {}, [ test ]);
			if (writable) {
				actions.append(' ', w.button(_('Edit'), 'cbi-button-edit', () => edit(source, index)));
				if (manual)
					actions.append(' ', w.button(_('Delete'), 'cbi-button-negative', () => {
						w.confirmAction(_('Delete target'), _('Delete %s? Collected domains and delivery progress will be kept.').format(source.name), () => {
							sources.splice(index, 1);
							refresh();
						});
					}));
			}
			const name = E('span', { style: 'overflow-wrap: anywhere' }, [ source.name ]);
			if (pending)
				name.appendChild(E('small', {}, [ ' ', _('(unsaved)') ]));
			return [ enabled, name, E('div', { style: 'overflow-wrap: anywhere' }, [ address ]), secret, actions ];
		}

		const save = async () => {
			try {
				if (settings.enabled && !sources.some(source => source.enabled))
					throw new Error(_('Enable at least one target or stop collection on the Overview page first.'));
				page.inert = true;
				await api.save({ ...settings, sources: sources });
				location.reload();
			}
			catch (err) {
				page.inert = false;
				api.notifyError(err);
			}
		};

		function refresh() {
			table.update(sources.map(renderRow));
			if (!writable)
				return;
			const dirty = sources.length !== settings.sources.length || sources.some((s, i) => s !== settings.sources[i]);
			footer.replaceChildren();
			if (dirty) {
				footer.append(
					E('p', { role: 'status' }, [ _('Apply changes before testing edited targets.') ]),
					E('div', { class: 'cbi-page-actions' }, [
						w.button(_('Save and apply'), 'cbi-button-apply important', save), ' ',
						w.button(_('Reset'), 'cbi-button-reset', () => {
							sources.splice(0, sources.length, ...settings.sources);
							refresh();
						})
					])
				);
			}
		}

		if (writable) {
			page.querySelector('.cbi-section-node').appendChild(E('div', { class: 'cbi-section-create' },
				w.button(_('Add target'), 'cbi-button-add', () => edit({ id: '', name: '', type: 'manual', enabled: true }, sources.length))));
			page.appendChild(footer);
		}
		refresh();
		return page;
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
