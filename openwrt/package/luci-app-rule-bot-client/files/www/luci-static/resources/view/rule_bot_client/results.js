'use strict';
'require view';
'require rule_bot_client.api as api';
'require rule_bot_client.widgets as w';

const pageSize = 200;
const first = { offset: 0, cursor: 'start' };

return view.extend({
	load: function() { return api.domains('', 0, pageSize, first.cursor).catch(error => ({ error })); },

	render: function(result) {
		const query = E('input', {
			type: 'search', class: 'cbi-input-text', maxlength: 128,
			placeholder: _('Search domains'), 'aria-label': _('Search domains')
		});
		const path = E('span', { class: 'rbc-path' });
		const count = E('span', { role: 'status' });
		const output = E('pre', { class: 'rbc-output', tabindex: 0, 'aria-label': _('Collected domains') });
		const error = E('div', { role: 'alert' });
		let term = '';
		let requestID = 0;
		const pages = [ first ];
		const previous = w.button(_('Previous page'), 'cbi-button-neutral', () => search(term, pages[pages.length - 2], -1));
		const next = w.button(_('Next page'), 'cbi-button-neutral', () =>
			search(term, { offset: result.next_offset, cursor: result.next_cursor }, 1));
		const total = w.button(_('Count matches'), 'cbi-button-neutral', async () => {
			const id = requestID;
			const data = await api.domains(term, 0, 1, 'total');
			if (id !== requestID)
				return;
			if (data.storage_id !== result.storage_id) {
				showError({ code: 'storage_changed', message: _('The results file changed. Refresh the list and try again.') });
				return;
			}
			result.matches = data.matches;
			showCount();
		});
		const download = w.button(_('Download all domains'), 'cbi-button-action', () => api.exportDomains());
		const clear = w.button(_('Clear collected data'), 'cbi-button-negative', () => {
			const { storage_id, path } = result;
			w.confirmAction(_('Clear collected data'),
				_('Permanently delete all domains and delivery progress at %s? This includes domains outside the search results. Other storage locations are unaffected.').format(path),
				async () => {
					await api.clear(storage_id);
					w.notice(_('Cleared domains and delivery progress in the current storage location.'));
					query.value = '';
					result = {};
					showPage();
					await search('');
				});
		});

		function showCount() {
			const length = result.items?.length || 0;
			total.hidden = !length || result.matches != null;
			if (length)
				count.textContent = result.matches != null
					? _('%d–%d of %d').format(result.offset + 1, result.offset + length, result.matches)
					: _('%d–%d').format(result.offset + 1, result.offset + length);
			else
				count.textContent = !result.items ? '' : term ? _('No matching domains') : _('No collected domains');
		}

		function showPage() {
			path.textContent = result.path || '';
			total.disabled = false;
			previous.disabled = !result.items || pages.length < 2;
			next.disabled = !result.more;
			download.disabled = !result.items;
			clear.disabled = !result.storage_id;
			output.hidden = !result.items?.length;
			output.textContent = result.items?.join('\n') || '';
			output.scrollTop = 0;
			showCount();
		}

		function showError(err) {
			error.replaceChildren(E('div', { class: 'alert-message error' }, api.errorNodes(err)));
			if (err.code === 'storage_changed')
				clear.disabled = total.disabled = previous.disabled = next.disabled = true;
		}

		async function search(value, page = first, direction = 0) {
			const id = ++requestID;
			previous.disabled = next.disabled = total.disabled = clear.disabled = true;
			try {
				const fresh = await api.domains(value, page.offset, pageSize, page.cursor);
				if (id !== requestID)
					return;
				if (direction > 0)
					pages.push(page);
				else if (direction < 0)
					pages.pop();
				else
					pages.length = 1;
				result = fresh;
				term = value;
				error.replaceChildren();
				showPage();
			}
			catch (err) {
				if (id === requestID) {
					showPage();
					showError(err);
				}
			}
		}

		const searchBar = E('form', { class: 'rbc-actions rbc-search', role: 'search', submit: ev => {
			ev.preventDefault();
			search(query.value.trim());
		} }, [
			query, E('button', { type: 'submit', class: 'btn cbi-button cbi-button-action' }, [ _('Search') ]),
			w.button(_('Reset'), 'cbi-button-reset', () => {
				query.value = '';
				return search('');
			})
		]);

		showPage();
		if (result.error)
			showError(result.error);
		return w.page(_('Local results'), [
			w.section(_('Collected domains'), [
				E('div', { class: 'rbc-toolbar' }, [
					path, w.actions([ w.button(_('Refresh'), 'cbi-button-neutral', () => search(query.value.trim())), download ])
				]),
				searchBar, error,
				E('div', { class: 'rbc-toolbar' }, [ w.actions([ count, total ]), w.actions([ previous, next ]) ]),
				output
			]),
			L.hasViewPermission() ? w.section(_('Danger zone'), [
				E('div', { class: 'rbc-toolbar' }, [
					E('span', {}, [ _('Clearing removes all domains and delivery progress in the current storage location, even when a filter is active.') ]),
					clear
				])
			]) : null
		]);
	},

	handleSaveApply: null,
	handleSave: null,
	handleReset: null
});
