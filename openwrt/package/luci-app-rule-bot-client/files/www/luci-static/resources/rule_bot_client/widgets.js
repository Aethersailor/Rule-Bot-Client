'use strict';
'require baseclass';
'require form';
'require ui';
'require rule_bot_client.api as api';

function button(label, style, action) {
	return E('button', {
		type: 'button',
		class: 'btn cbi-button ' + style,
		click: ui.createHandlerFn(null, action)
	}, [ label ]);
}

function confirmAction(title, message, action, style) {
	const cancel = E('button', { class: 'btn', click: ui.hideModal }, [ _('Cancel') ]);
	ui.showModal(title, [
		E('p', {}, [ message ]),
		E('div', { class: 'right' }, [
			cancel, ' ',
			button(title, style || 'cbi-button-negative', async () => {
				cancel.disabled = true;
				try {
					await action();
					ui.hideModal();
				}
				catch (err) {
					ui.hideModal();
					api.notifyError(err);
				}
			})
		])
	]);
}

function row(title, content, description) {
	const input = content instanceof Element && content.querySelector('input');
	const label = E('label', { class: 'cbi-value-title', for: input ? input.id : null }, [ title ]);
	const field = E('div', { class: 'cbi-value-field', style: 'overflow-wrap: anywhere' },
		Array.isArray(content) ? content : [ content ]);
	if (description)
		field.appendChild(E('div', { class: 'cbi-value-description' }, [ description ]));
	return E('div', { class: 'cbi-value' }, [
		label, field
	]);
}

function flag(section, option, title, description) {
	// JSONMap reads boolean properties as strings.
	const o = section.option(form.Flag, option, title, description);
	o.enabled = 'true';
	o.disabled = o.default = 'false';
	return o;
}

return baseclass.extend({
	button: button,
	confirmAction: confirmAction,
	row: row,
	flag: flag,

	section: function(title, children) {
		return E('div', { class: 'cbi-section' }, [
			E('h3', {}, [ title ]),
			E('div', { class: 'cbi-section-node' }, children)
		]);
	},

	date: function(value) {
		return value && !value.startsWith('0001-') ? new Date(value).toLocaleString() : '–';
	},

	notice: function(message) {
		// Early LuCI 24.10 releases take the timeout in addNotification().
		const notify = ui.addTimeLimitedNotification || ui.addNotification;
		notify.call(ui, null, E('p', {}, [ message ]), 4000, 'info');
	}
});
