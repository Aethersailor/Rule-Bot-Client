'use strict';
'require view';
'require ui';
'require rule_bot_client.api as api';

return view.extend({
	load: function() { return api.domains('', 0, 200); },
	renderRows: function(result) {
		return E('pre', { style: 'max-height: 55vh; overflow: auto' }, (result.items || []).join('\n') || _('No collected domains'));
	},
	render: function(result) {
		const query = E('input', { class: 'cbi-input-text', placeholder: _('Search') });
		const output = E('div', {}, this.renderRows(result));
		let searchTerm = '';
		let requestID = 0;
		const showPage = (term, offset) => {
			const id = ++requestID;
			return api.domains(term, offset, 200).then(fresh => {
				if (id !== requestID) return;
				result = fresh;
				searchTerm = term;
				output.replaceChildren(this.renderRows(result));
				previous.disabled = result.offset === 0;
				next.disabled = !result.more;
			}).catch(api.notifyError);
		};
		const search = ui.createHandlerFn(this, function() {
			return showPage(query.value, 0);
		});
		const previous = E('button', { class: 'btn', disabled: true, click: () => showPage(searchTerm, Math.max(0, result.offset - 200)) }, _('Previous page'));
		const next = E('button', { class: 'btn', disabled: !result.more, click: () => showPage(searchTerm, result.next_offset) }, _('Next page'));
		const download = function() {
			return api.exportDomains().then(function(data) { api.download(data.filename, data.content, 'text/plain;charset=utf-8'); }).catch(api.notifyError);
		};
		const clear = function() {
			if (!confirm(_('Clear domains and Rule-Bot state together? This cannot be undone.'))) return;
			return api.clear().then(function() { location.reload(); }).catch(api.notifyError);
		};
		return E('div', {}, [
			E('h2', {}, _('Rule-Bot Client') + ' - ' + _('Local results')),
			E('p', {}, _('Search is bounded and reads only the fixed active output path.')),
			E('div', {}, [ query, ' ', E('button', { class: 'btn cbi-button-action', click: search }, _('Search')) ]),
			output,
			E('div', {}, [ previous, ' ', next ]),
			E('div', { class: 'cbi-page-actions' }, [
				E('button', { class: 'btn cbi-button-action', click: download }, _('Download')), ' ',
				E('button', { class: 'btn cbi-button-negative', click: clear }, _('Clear safely'))
			])
		]);
	},
	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
