'use strict';
'require view';
'require form';
'require dom';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

return view.extend({
	load: function() {
		return L.hasViewPermission() ? api.configEdit() : api.config();
	},

	render: async function(settings) {
		const container = E('div', { class: 'rbc' });
		await this.renderForm(container, settings);
		return container;
	},

	renderForm: async function(container, settings) {
		const bot = settings.rule_bot;
		const map = new form.JSONMap({
			collection: { ...settings },
			storage: { ...settings.storage },
			delivery: { ...bot, work_mode: settings.work_mode }
		}, _('Collection and Rule-Bot'));
		map.readonly = !L.hasViewPermission();

		const delivery = map.section(form.NamedSection, 'delivery', 'delivery', _('Collection destination'));
		let o = delivery.option(form.ListValue, 'work_mode', _('Work mode'));
		o.widget = 'radio';
		o.value('local', _('Local collection only'));
		o.value('rulebot', _('Local collection and Rule-Bot'));
		if (map.readonly) {
			o = delivery.option(form.DummyValue, 'token_set', _('Token'));
			o.cfgvalue = () => bot.token_set ? _('Configured') : _('Not configured');
		}
		else {
			o = delivery.option(form.Value, 'endpoint', _('Complete endpoint'),
				_('Include the full path. Domains accepted by the public Rule-Bot service may be published on GitHub.'));
			o.placeholder = 'https://rule-bot.example/api/hidden/path';
			o.depends('work_mode', 'rulebot');
			o.rmempty = false;

			o = delivery.option(form.Value, 'token', _('Token'));
			o.password = true;
			o.placeholder = bot.token_set ? _('Token configured; leave empty to preserve') : _('Paste token');
			o.rmempty = !!bot.token_set;
			o.depends('work_mode', 'rulebot');

			if (bot.token_set) {
				o = w.flag(delivery.option(form.Flag, 'clear_token', _('Clear existing token'),
					_('Leave this unchecked to keep the token for later use.')));
				o.depends('work_mode', 'local');
			}
			o = delivery.option(form.Value, 'proxy_url', _('Outbound proxy URL'), bot.proxy_credentials_set
				? _('Saved proxy credentials are hidden. Enter the full URL with credentials to change the proxy.')
				: _('Optional. Supports HTTP, HTTPS, SOCKS5 and SOCKS5H.'));
			o.placeholder = 'http://127.0.0.1:7890';
			o.depends('work_mode', 'rulebot');
			if (bot.proxy_credentials_set) {
				o = w.flag(delivery.option(form.Flag, 'clear_proxy_credentials', _('Remove saved proxy credentials')));
				o.depends({ work_mode: 'rulebot', proxy_url: bot.proxy_url });
			}
		}
		o = w.flag(delivery.option(form.Flag, 'send_existing', _('Send existing domains'),
			_('Only applies before the first delivery. When re-enabled, delivery resumes from the saved position.')));
		o.depends('work_mode', 'rulebot');

		const collection = map.section(form.NamedSection, 'collection', 'collection', _('Local collection'));
		o = collection.option(form.ListValue, 'domain_mode', _('Domain mode'),
			_('For example, save example.co.uk instead of mail.example.co.uk to limit the detail stored locally.'));
		o.value('registrable_domain', _('Registrable domain'));
		o.value('hostname', _('Full hostname'));

		w.flag(collection.option(form.Flag, 'include_failed_connections', _('Include failed connections'),
			_('Collect domains from failed connections that matched the final MATCH rule.')));
		o = w.flag(collection.option(form.Flag, 'include_single_label_hosts', _('Include single-label hosts'),
			_('Also collect names without a dot, such as printer.')));
		o.depends('domain_mode', 'hostname');
		o = collection.option(form.Value, 'flush_interval', _('Flush interval'),
			_('Write collected domains to disk every 100ms to 10m. The default is 5s.'));
		o.rmempty = false;
		o.placeholder = '5s';

		const storage = map.section(form.NamedSection, 'storage', 'storage', _('Storage'));
		o = storage.option(form.ListValue, 'mode', _('Storage mode'),
			_('Changing storage does not move existing data. Temporary data is lost on reboot.'));
		o.value('persistent', _('Persistent storage') + ' (/etc)');
		o.value('temporary', _('Temporary storage') + ' (/tmp)');
		o.value('external', _('External mount'));
		o = storage.option(form.Value, 'external_path', _('External data directory'),
			_('Use a dedicated subdirectory on a mounted drive under /mnt. If the drive is unavailable, collection stops.'));
		o.placeholder = '/mnt/usb/rule-bot-client';
		o.depends('mode', 'external');
		o.rmempty = false;

		const node = await map.render();
		const advanced = E('details', { class: 'rbc-advanced' }, [
			E('summary', {}, [ _('Connection filters and flush interval') ])
		]);
		const collectionNode = node.querySelector('[data-section-id="collection"]');
		collectionNode.appendChild(advanced);
		for (const field of collectionNode.querySelectorAll('.cbi-value:not([data-name="domain_mode"])'))
			advanced.appendChild(field);
		dom.content(container, node);
		if (map.readonly)
			return;

		const save = async () => {
			try {
				map.checkDepends();
				await map.parse();
				const local = collection.formvalue('collection');
				const disk = storage.formvalue('storage');
				const send = delivery.formvalue('delivery');
				const ruleBot = { ...bot, enabled: send.work_mode === 'rulebot' };
				if (ruleBot.enabled) {
					ruleBot.endpoint = send.endpoint;
					ruleBot.token = send.token;
					ruleBot.proxy_url = send.proxy_url;
					ruleBot.send_existing = send.send_existing === 'true';
					if (send.proxy_url !== bot.proxy_url || send.clear_proxy_credentials === 'true')
						ruleBot.proxy_credentials_set = false;
				}
				else {
					ruleBot.clear_token = send.clear_token === 'true';
				}

				node.inert = true;
				const result = await api.save({
					...settings,
					domain_mode: local.domain_mode,
					flush_interval: local.flush_interval,
					include_failed_connections: local.include_failed_connections === 'true',
					include_single_label_hosts: local.domain_mode === 'hostname'
						? local.include_single_label_hosts === 'true' : settings.include_single_label_hosts,
					storage: { mode: disk.mode, external_path: disk.mode === 'external' ? disk.external_path : '' },
					work_mode: send.work_mode,
					rule_bot: ruleBot
				});
				w.saved(result);
				await this.renderForm(container, result.config);
			}
			catch (err) {
				node.inert = false;
				if (advanced.querySelector('.cbi-input-invalid'))
					advanced.open = true;
				api.notifyError(err);
			}
		};

		node.appendChild(E('div', { class: 'cbi-page-actions rbc-actions' }, [
			w.button(_('Save and apply'), 'cbi-button-apply important', save),
			w.button(_('Reset'), 'cbi-button-reset', () => this.renderForm(container, settings))
		]));
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
