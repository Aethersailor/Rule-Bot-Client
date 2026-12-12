'use strict';
'require view';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

const pageSize = 200;

return view.extend({
	load: function() { return api.domains('', 0, pageSize).catch(err => ({ error: err })); },

	render: function(result) {
		if (result.error)
			return E('div', { class: 'cbi-map' }, [
				E('h2', {}, [ _('Local results') ]),
				E('div', { class: 'alert-message error' }, api.errorNodes(result.error)),
				w.button(_('Refresh'), 'cbi-button-action', () => location.reload())
			]);

		const query = E('input', {
			type: 'search', class: 'cbi-input-text', maxlength: 128,
			placeholder: 'example.org', 'aria-label': _('Search domains')
		});
		const count = E('span', { role: 'status' });
		const output = E('pre', { tabindex: 0, style: 'max-height: 50vh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere' });
		let term = '';
		let requestID = 0;
		const previous = E('button', { class: 'btn', click: () => search(term, Math.max(0, result.offset - pageSize)) }, [ _('Previous page') ]);
		const next = E('button', { class: 'btn', click: () => search(term, result.next_offset) }, [ _('Next page') ]);

		function showPage() {
			const items = result.items;
			previous.disabled = result.offset === 0;
			next.disabled = !result.more;
			count.textContent = items.length
				? _('%d–%d of %d').format(result.offset + 1, result.offset + items.length, result.matches)
				: term ? _('No matching domains') : _('No collected domains');
			output.hidden = !items.length;
			output.textContent = items.join('\n');
			output.scrollTop = 0;
		}

		async function search(value, offset) {
			const id = ++requestID;
			try {
				const fresh = await api.domains(value, offset, pageSize);
				if (id === requestID) {
					term = value;
					result = fresh;
					showPage();
				}
			}
			catch (err) {
				api.notifyError(err);
			}
		}

		const searchBar = E('form', { role: 'search', submit: ev => {
			ev.preventDefault();
			search(query.value.trim(), 0);
		} }, [
			query, ' ', E('button', { type: 'submit', class: 'btn cbi-button cbi-button-action' }, [ _('Search') ]), ' ',
			w.button(_('Reset'), 'cbi-button-reset', () => {
				query.value = '';
				return search('', 0);
			})
		]);
		const actions = [
			w.button(_('Download all domains'), 'cbi-button-action', () => api.exportDomains()
				.then(data => api.download(data.filename, data.content, 'text/plain;charset=utf-8')).catch(api.notifyError))
		];
		if (L.hasViewPermission())
			actions.push(' ', w.button(_('Clear collected data'), 'cbi-button-negative', () => {
				w.confirmAction(_('Clear collected data'),
					_('Permanently delete all domains and delivery progress in the current storage location? This includes domains outside the search results. Other storage locations are unaffected.'),
					async () => {
						await api.clear();
						query.value = '';
						await search('', 0);
						w.notice(_('Cleared domains and delivery progress in the current storage location.'));
					});
			}));

		showPage();
		return E('div', { class: 'cbi-map' }, [
			E('h2', {}, [ _('Local results') ]),
			w.section(_('Collected domains'), [
				searchBar, E('p', {}, [ count ]), output,
				E('div', {}, [ previous, ' ', next ])
			]),
			E('div', { class: 'cbi-page-actions' }, actions)
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
