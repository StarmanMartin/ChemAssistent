package views

// Code generated from element_generic.UNITS (chem-units' unit table); DO NOT EDIT.

// unitSystem is one unit system: its units in order (the first is the default).
type unitSystem struct {
	name  string
	units []unitEntry
}

type unitEntry struct{ key, label string }

var unitSystems = []unitSystem{
	{"acceleration", []unitEntry{
		{"mm_s2", "mm/s²"},
	}},
	{"agitation", []unitEntry{
		{"rpm", "rpm"},
	}},
	{"amount_enzyme", []unitEntry{
		{"u", "U"},
		{"mu", "mU"},
		{"kat", "kat"},
		{"mkat", "mkat"},
		{"µkat", "µkat"},
		{"nkat", "nkat"},
	}},
	{"amount_substance", []unitEntry{
		{"mol", "mol"},
		{"mmol", "mmol"},
		{"umol", "µmol"},
		{"nmol", "nmol"},
		{"pmol", "pmol"},
	}},
	{"areal_density", []unitEntry{
		{"kg_m2", "kg m⁻²"},
		{"t_m2", "t m⁻²"},
		{"kg_cm2", "kg cm⁻²"},
		{"g_m2", "g m⁻²"},
	}},
	{"molarity", []unitEntry{
		{"mol_l", "mol/L"},
		{"mmol_l", "mmol/L"},
		{"umol_l", "µmol/L"},
		{"nmol_l", "nmol/L"},
		{"pmol_l", "pmol/L"},
	}},
	{"chem_distances", []unitEntry{
		{"angstrom", "Å"},
	}},
	{"concentration", []unitEntry{
		{"ng_l", "ng/L"},
		{"mg_l", "mg/L"},
		{"g_l", "g/L"},
	}},
	{"conductivity", []unitEntry{
		{"s_m", "S/m"},
		{"ms_cm", "mS/cm"},
	}},
	{"currency", []unitEntry{
		{"eur", "EUR"},
		{"chf", "CHF"},
		{"gbp", "GBP"},
		{"usd", "USD"},
		{"jpy", "JPY"},
	}},
	{"current", []unitEntry{
		{"A", "A"},
		{"mA", "mA"},
		{"uA", "µA"},
		{"nA", "nA"},
	}},
	{"c_rate", []unitEntry{
		{"c_h", "1/h"},
	}},
	{"degree", []unitEntry{
		{"degree", "°"},
	}},
	{"density", []unitEntry{
		{"g_cm3", "g/cm³"},
		{"kg_l", "kg/l"},
	}},
	{"dimensionless_concentration", []unitEntry{
		{"ppm", "ppm"},
		{"ppb", "ppb"},
	}},
	{"duration", []unitEntry{
		{"d", "d"},
		{"h", "h"},
		{"min", "m"},
		{"s", "s"},
		{"y", "y"},
	}},
	{"elastic_modulus", []unitEntry{
		{"m_pa", "MPa"},
		{"k_pa", "kPa"},
		{"pa", "Pa"},
	}},
	{"electric_charge_c", []unitEntry{
		{"ec_c", "C"},
	}},
	{"electric_charge_mol", []unitEntry{
		{"ec_mol", "C/mol"},
	}},
	{"electric_field", []unitEntry{
		{"v_m", "V/m"},
	}},
	{"electrical_capacity", []unitEntry{
		{"mah", "mAh"},
		{"ah", "Ah"},
		{"as", "As"},
		{"c", "C"},
	}},
	{"electrical_potential", []unitEntry{
		{"v_re", "V vs. RE"},
		{"mv_re", "mV vs. RE"},
		{"mv_ce", "mV vs. CE"},
		{"v_ce", "V vs. CE"},
	}},
	{"energy", []unitEntry{
		{"eV", "eV"},
		{"keV", "keV"},
		{"j", "J"},
		{"k_j", "kJ"},
		{"kWh", "kWh"},
	}},
	{"free_energy", []unitEntry{
		{"kj_mol", "kJ/mol"},
	}},
	{"enzyme_activity", []unitEntry{
		{"u_l", "U/L"},
		{"u_ml", "U/mL"},
		{"u_g", "U/g"},
		{"u_mg", "U/mg"},
	}},
	{"faraday", []unitEntry{
		{"faraday", "Fd"},
	}},
	{"flow_rate", []unitEntry{
		{"l_m", "L/min"},
		{"ml_min", "mL/min"},
		{"ul_min", "µL/min"},
		{"ml_h", "mL/h"},
	}},
	{"frequency", []unitEntry{
		{"hz", "Hz"},
		{"khz", "kHz"},
		{"mhz", "MHz"},
	}},
	{"heating_rate", []unitEntry{
		{"k_min", "K/min"},
		{"k_s", "K/s"},
		{"k_h", "K/h"},
		{"degc_min", "°C min⁻¹"},
		{"degc_s", "°C s⁻¹"},
		{"degc_h", "°C h⁻¹"},
	}},
	{"length", []unitEntry{
		{"mm", "mm"},
		{"cm", "cm"},
		{"m", "m"},
	}},
	{"magnetic_flux_density", []unitEntry{
		{"T", "T"},
	}},
	{"mass", []unitEntry{
		{"g", "g"},
		{"mg", "mg"},
		{"ug", "µg"},
		{"kg", "kg"},
	}},
	{"mass_flow", []unitEntry{
		{"g_min", "g/min"},
		{"kg_h", "kg/h"},
		{"kg_s", "kg/s"},
		{"g_s", "g/s"},
		{"mg_s", "mg/s"},
	}},
	{"mass_fraction", []unitEntry{
		{"wt_p", "wt.%"},
	}},
	{"mass_loading", []unitEntry{
		{"g_cm2", "g cm⁻²"},
		{"mg_cm2", "mg cm⁻²"},
	}},
	{"mass_molecule", []unitEntry{
		{"dalton", "D"},
		{"kilo_dalton", "kD"},
	}},
	{"molar_conductivity", []unitEntry{
		{"s_cm2_mol", "S cm² mol⁻¹"},
	}},
	{"molar_entropy", []unitEntry{
		{"j_mol_k", "J/(mol*K)"},
	}},
	{"molecular_weight", []unitEntry{
		{"g_mol", "g/mol"},
	}},
	{"percentage", []unitEntry{
		{"p", "%"},
	}},
	{"power", []unitEntry{
		{"watt", "W"},
	}},
	{"pressure", []unitEntry{
		{"atm", "atm"},
		{"pa", "Pa"},
		{"kpa", "kPa"},
		{"mpa", "MPa"},
		{"hpa", "hPa"},
		{"torr", "Torr"},
		{"bar", "bar"},
		{"mbar", "mbar"},
	}},
	{"process_rate", []unitEntry{
		{"1_s", "1/s"},
		{"1_min", "1/min"},
		{"1_h", "1/h"},
	}},
	{"rate_constant", []unitEntry{
		{"1_m_s", "1/(M*s)"},
	}},
	{"reaction_rate", []unitEntry{
		{"mol_lmin", "mol L⁻¹ min⁻¹"},
		{"mol_lsec", "mol L⁻¹ s⁻¹"},
	}},
	{"resolution", []unitEntry{
		{"px", "px"},
		{"mp", "MP"},
	}},
	{"scan_rate", []unitEntry{
		{"mv_s", "mV/s"},
		{"v_s", "V/s"},
	}},
	{"space_time_yield", []unitEntry{
		{"kg_m3_d", "kg/(m³*d)"},
		{"kg_m3_h", "kg/(m³*h)"},
		{"g_l_h", "g/(L*h)"},
		{"mg_ml_h", "mg/(mL*h)"},
		{"g_l_min", "g/(L*min)"},
		{"g_m3_s", "g/(m³*s)"},
	}},
	{"specific_current", []unitEntry{
		{"ma_g", "mA/g"},
		{"a_g", "A/g"},
		{"ma_cm2", "mA/cm²"},
		{"a_cm2", "A/cm²"},
		{"a_mm2", "A/mm²"},
	}},
	{"specific_electrical_capacity", []unitEntry{
		{"mah_g", "mAh/g"},
		{"ah_g", "Ah/g"},
	}},
	{"specific_surface_area", []unitEntry{
		{"m2_g", "m²/g"},
	}},
	{"specific_volume", []unitEntry{
		{"cm3_g", "cm³/g"},
	}},
	{"speed", []unitEntry{
		{"cm_s", "cm/s"},
		{"mm_s", "mm/s"},
		{"um_m", "µm/min"},
		{"nm_m", "nm/min"},
		{"cm_h", "cm/h"},
		{"mm_h", "mm/h"},
	}},
	{"subatomic_length", []unitEntry{
		{"um", "µm"},
		{"nm", "nm"},
		{"pm", "pm"},
	}},
	{"surface", []unitEntry{
		{"a_2", "A²"},
		{"um_2", "µm²"},
		{"mm_2", "mm²"},
		{"cm_2", "cm²"},
	}},
	{"temperature", []unitEntry{
		{"C", "°C"},
		{"F", "°F"},
		{"K", "K"},
	}},
	{"tensile_force", []unitEntry{
		{"n", "N"},
		{"kn", "kN"},
		{"mn", "mN"},
	}},
	{"tensile_stress", []unitEntry{
		{"n_cm2", "N cm⁻²"},
		{"n_mm2", "N mm⁻²"},
	}},
	{"turnover_number", []unitEntry{
		{"1_s", "1/s"},
		{"1_m", "1/min"},
	}},
	{"viscosity", []unitEntry{
		{"pas", "Pas"},
		{"mpas", "mPas"},
	}},
	{"kinematic_viscosity", []unitEntry{
		{"m2_s", "m²/s"},
	}},
	{"voltage", []unitEntry{
		{"mv", "mV"},
		{"v", "V"},
		{"kv", "kV"},
	}},
	{"volumes", []unitEntry{
		{"l", "l"},
		{"ml", "ml"},
		{"ul", "µl"},
		{"nl", "nl"},
	}},
	{"volume_fraction", []unitEntry{
		{"vol_p", "vol.%"},
	}},
	{"volumes_metric", []unitEntry{
		{"cm3", "cm³"},
		{"mm3", "mm³"},
		{"m3", "m³"},
	}},
}
