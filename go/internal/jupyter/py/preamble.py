if "_ca_exchange" not in globals():
    import pathlib as _ca_pathlib
    _ca_exchange = _ca_pathlib.Path.cwd()
    _ca_fresh = True
else:
    _ca_fresh = False
exchange = _ca_exchange
