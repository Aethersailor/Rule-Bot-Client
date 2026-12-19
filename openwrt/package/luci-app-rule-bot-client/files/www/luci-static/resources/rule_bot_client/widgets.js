'use strict';
'require baseclass';
'require ui';
'require rule_bot_client.api as api';

// Keep keyboard focus and let the view own the disabled state after an action.
function button(label, style, action) {
	const node = E('button', { type: 'button', class: 'btn cbi-button ' + style }, [ label ]);
	node.addEventListener('click', async ev => {
		if (node.hasAttribute('aria-busy'))
			return;
		try {
			const result = action(ev);
			if (result instanceof Promise) {
				node.setAttribute('aria-busy', 'true');
				node.classList.add('spinning');
				await result;
			}
		}
		catch (err) {
			api.notifyError(err);
		}
		finally {
			node.removeAttribute('aria-busy');
			node.classList.remove('spinning');
		}
	});
	return node;
}

function confirmAction(title, message, action, style) {
	const trigger = document.activeElement;
	const cancel = button(_('Cancel'), 'cbi-button-neutral', close);
	function close() {
		ui.hideModal();
		trigger.focus();
	}
	ui.showModal(title, [
		E('p', {}, [ message ]),
		E('div', { class: 'right rbc-actions' }, [
			cancel, button(title, style || 'cbi-button-negative', async () => {
				cancel.disabled = true;
				try {
					await action();
				}
				finally {
					close();
				}
			})
		])
	], 'rbc');
	cancel.focus();
}

function row(title, content, description) {
	const input = content instanceof Element && content.querySelector('input');
	const label = E(input ? 'label' : 'div', { class: 'cbi-value-title', for: input ? input.id : null }, [ title ]);
	const field = E('div', { class: 'cbi-value-field' }, Array.isArray(content) ? content : [ content ]);
	if (description)
		field.appendChild(E('div', { class: 'cbi-value-description' }, [ description ]));
	return E('div', { class: 'cbi-value' }, [ label, field ]);
}

async function probe(source) {
	const trigger = document.activeElement;
	const content = E('div', { role: 'status' }, [ E('p', { class: 'spinning' }, [ source.name ]) ]);
	const close = button(_('Close'), 'cbi-button-neutral', () => {
		ui.hideModal();
		trigger.focus();
	});
	ui.showModal(_('Test connection'), [ content, E('div', { class: 'right rbc-actions' }, [ close ]) ], 'rbc');
	close.focus();
	try {
		const result = await api.probe(source.id);
		content.replaceChildren(
			E('p', { class: 'rbc-state rbc-ok' }, [ source.name, ' · ', _('Connected') ]),
			row(_('Controller URL'), result.url),
			row(_('Mihomo version'), result.version?.version || '–'),
			row(_('Test duration'), result.latency_ms + ' ms'),
			api.detailNode(_('Technical details'), JSON.stringify(result, null, 2))
		);
	}
	catch (err) {
		content.replaceChildren(E('p', { class: 'rbc-state rbc-warn' }, [ source.name ]), ...api.errorNodes(err));
	}
}

function notice(message) {
	// Early LuCI 24.10 releases take the timeout in addNotification().
	const notify = ui.addTimeLimitedNotification || ui.addNotification;
	notify.call(ui, null, E('p', { role: 'status' }, [ message ]), 4000, 'info');
}

document.head.appendChild(E('link', { rel: 'stylesheet', href: L.resource('rule_bot_client/style.css') }));

return baseclass.extend({
	button: button,
	confirmAction: confirmAction,
	row: row,
	probe: probe,
	notice: notice,

	flag: function(o) {
		// JSONMap reads boolean properties as strings.
		o.enabled = 'true';
		o.disabled = o.default = 'false';
		return o;
	},

	page: function(title, children) {
		return E('div', { class: 'cbi-map rbc' }, [ E('h2', {}, [ title ]), ...children ]);
	},

	section: function(title, children) {
		return E('div', { class: 'cbi-section' }, [
			E('h3', {}, [ title ]),
			E('div', { class: 'cbi-section-node rbc-body' }, children)
		]);
	},

	actions: function(children) {
		return E('div', { class: 'rbc-actions' }, children);
	},

	link: function(page, title) {
		return E('a', { href: L.url('admin/services/rule_bot_client', page) }, [ title ]);
	},

	date: function(value) {
		return value && !value.startsWith('0001-') ? new Date(value).toLocaleString() : '–';
	},

	saved: function(result) {
		if (!result.changed)
			notice(_('No settings changed.'));
		else
			notice(result.config.enabled ? _('Settings saved. The service is running.') : _('Settings saved. Collection is disabled.'));
	}
});
