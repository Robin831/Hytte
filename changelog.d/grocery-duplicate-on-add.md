category: Fixed
- **Grocery list showed new items twice** - Adding an item showed it twice when the live (SSE) update arrived before the add request's own reply; only one row was ever stored, and a reload showed it once.
